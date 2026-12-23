package kafka

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/goleak"

	"github.com/aquamarine66/tripgo-course/internal/model"
)

const (
	testEventsTopic = "trip.events.v1"
	testDLQTopic    = "trip.commands.v1.dlq"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

type stubRecordProducer struct {
	records []*kgo.Record
	err     error
}

func (s *stubRecordProducer) ProduceSync(_ context.Context, rs ...*kgo.Record) kgo.ProduceResults {
	s.records = append(s.records, rs...)
	results := make(kgo.ProduceResults, len(rs))
	for i, r := range rs {
		results[i] = kgo.ProduceResult{Record: r, Err: s.err}
	}
	return results
}

func (s *stubRecordProducer) Close() {}

type stubProducerMetrics struct {
	durations []string
	events    []struct {
		eventType string
		result    string
	}
}

func (m *stubProducerMetrics) ObserveMessagingPublishDuration(_ context.Context, _ float64, destination string) {
	m.durations = append(m.durations, destination)
}

func (m *stubProducerMetrics) IncEventPublished(_ context.Context, eventType, result string) {
	m.events = append(m.events, struct {
		eventType string
		result    string
	}{eventType: eventType, result: result})
}

func TestHeaderCarrier_CaseInsensitiveAndTraceContext(t *testing.T) {
	var headers []kgo.RecordHeader
	carrier := &HeaderCarrier{Headers: &headers}

	carrier.Set("Content-Type", "application/json")
	carrier.Set("content-type", "application/json+v2")
	require.Len(t, headers, 1)
	require.Equal(t, "application/json+v2", carrier.Get("CONTENT-TYPE"))
	require.Equal(t, []string{"Content-Type"}, carrier.Keys())

	tp := sdktrace.NewTracerProvider()
	defer func() { _ = tp.Shutdown(context.Background()) }()

	ctx, span := tp.Tracer("test").Start(context.Background(), "parent")
	expectedTraceID := span.SpanContext().TraceID()
	defer span.End()

	prop := propagation.TraceContext{}
	prop.Inject(ctx, carrier)

	extracted := prop.Extract(context.Background(), carrier)
	require.Equal(t, expectedTraceID, trace.SpanContextFromContext(extracted).TraceID())
}

func TestProducer_PublishTripCompleted_KeyHeadersAndBody(t *testing.T) {
	stub := &stubRecordProducer{}
	metrics := &stubProducerMetrics{}

	tp := sdktrace.NewTracerProvider()
	defer func() { _ = tp.Shutdown(context.Background()) }()

	prod := newProducerWithClient(stub, ProducerConfig{
		EventsTopic: testEventsTopic,
		DLQTopic:    testDLQTopic,
		Tracer:      tp.Tracer("test"),
		Propagator:  propagation.TraceContext{},
		Metrics:     metrics,
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	}, time.Second)

	ctx, span := tp.Tracer("test").Start(context.Background(), "finish-trip")
	expectedTraceID := span.SpanContext().TraceID()
	defer span.End()

	eventID := uuid.New()
	tripID := uuid.New()
	event := model.TripCompletedEvent{
		EventID:    eventID,
		EventType:  "trip.completed",
		TripID:     tripID,
		UserID:     uuid.New(),
		DriverID:   uuid.New(),
		Price:      1450,
		StartedAt:  time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Second),
		FinishedAt: time.Now().UTC().Truncate(time.Second),
		OccurredAt: time.Now().UTC().Truncate(time.Second),
	}

	err := prod.PublishTripCompleted(ctx, event)
	require.NoError(t, err)
	require.Len(t, stub.records, 1)

	rec := stub.records[0]
	require.Equal(t, testEventsTopic, rec.Topic)
	require.Equal(t, []byte(tripID.String()), rec.Key)

	carrier := &HeaderCarrier{Headers: &rec.Headers}
	require.Equal(t, "trip.completed", carrier.Get("event_type"))
	require.Equal(t, eventID.String(), carrier.Get("event_id"))
	require.Equal(t, "application/json", carrier.Get("content-type"))

	extracted := propagation.TraceContext{}.Extract(context.Background(), carrier)
	require.Equal(t, expectedTraceID, trace.SpanContextFromContext(extracted).TraceID())

	var decoded model.TripCompletedEvent
	require.NoError(t, json.Unmarshal(rec.Value, &decoded))
	require.Equal(t, event, decoded)

	require.Equal(t, []string{testEventsTopic}, metrics.durations)
	require.Len(t, metrics.events, 1)
	require.Equal(t, "trip.completed", metrics.events[0].eventType)
	require.Equal(t, "ok", metrics.events[0].result)
}

func TestProducer_PublishTripCompleted_ErrorRecordsMetric(t *testing.T) {
	stub := &stubRecordProducer{err: errors.New("broker offline")}
	metrics := &stubProducerMetrics{}

	prod := newProducerWithClient(stub, ProducerConfig{
		EventsTopic: testEventsTopic,
		DLQTopic:    testDLQTopic,
		Metrics:     metrics,
	}, time.Second)

	err := prod.PublishTripCompleted(context.Background(), model.TripCompletedEvent{
		EventID:   uuid.New(),
		EventType: "trip.completed",
		TripID:    uuid.New(),
	})
	require.Error(t, err)
	require.Len(t, metrics.events, 1)
	require.Equal(t, "error", metrics.events[0].result)
}

func TestProducer_WriteDLQ_SetsAllRequiredHeaders(t *testing.T) {
	stub := &stubRecordProducer{}
	metrics := &stubProducerMetrics{}

	prod := newProducerWithClient(stub, ProducerConfig{
		EventsTopic: testEventsTopic,
		DLQTopic:    testDLQTopic,
		Metrics:     metrics,
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	}, time.Second)

	occurred := time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)
	err := prod.WriteDLQ(context.Background(), DLQRecord{
		OriginalTopic:     "trip.commands.v1",
		OriginalPartition: 2,
		OriginalOffset:    99,
		Key:               []byte("driver-1"),
		Value:             []byte(`{"broken":true}`),
		Headers:           []kgo.RecordHeader{{Key: "content-type", Value: []byte("application/json")}},
		Reason:            "invalid_payload",
		Error:             "price is required",
		OccurredAt:        occurred,
	})
	require.NoError(t, err)
	require.Len(t, stub.records, 1)

	rec := stub.records[0]
	require.Equal(t, testDLQTopic, rec.Topic)
	require.Equal(t, []byte("driver-1"), rec.Key)
	require.Equal(t, []byte(`{"broken":true}`), rec.Value)

	carrier := &HeaderCarrier{Headers: &rec.Headers}
	require.Equal(t, "application/json", carrier.Get("content-type"))
	require.Equal(t, "invalid_payload", carrier.Get("dlq.reason"))
	require.Equal(t, "price is required", carrier.Get("dlq.error"))
	require.Equal(t, "trip.commands.v1", carrier.Get("dlq.original_topic"))
	require.Equal(t, "2", carrier.Get("dlq.original_partition"))
	require.Equal(t, "99", carrier.Get("dlq.original_offset"))
	require.Equal(t, "2026-08-24T12:00:00Z", carrier.Get("dlq.occurred_at"))
}
