package kafka

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/aquamarine66/tripgo-course/internal/model"
)

const (
	defaultProduceTimeout = 3 * time.Second
	headerContentType     = "content-type"
	headerEventType       = "event_type"
	headerEventID         = "event_id"
	contentTypeJSON       = "application/json"

	dlqHeaderReason            = "dlq.reason"
	dlqHeaderError             = "dlq.error"
	dlqHeaderOriginalTopic     = "dlq.original_topic"
	dlqHeaderOriginalPartition = "dlq.original_partition"
	dlqHeaderOriginalOffset    = "dlq.original_offset"
	dlqHeaderOccurredAt        = "dlq.occurred_at"
)

type producerMetrics interface {
	ObserveMessagingPublishDuration(ctx context.Context, seconds float64, destination string)
	IncEventPublished(ctx context.Context, eventType, result string)
}

type recordProducer interface {
	ProduceSync(ctx context.Context, rs ...*kgo.Record) kgo.ProduceResults
	Close()
}

// настройки продьюсера доменных событий и DLQ
type ProducerConfig struct {
	Brokers        []string
	EventsTopic    string
	DLQTopic       string
	ProduceTimeout time.Duration
	Tracer         trace.Tracer
	Propagator     propagation.TextMapPropagator
	Metrics        producerMetrics
	Logger         *slog.Logger
}

// данные для отправки необработанного сообщения в топик DLQ
type DLQRecord struct {
	OriginalTopic     string
	OriginalPartition int32
	OriginalOffset    int64
	Key               []byte
	Value             []byte
	Headers           []kgo.RecordHeader
	Reason            string
	Error             string
	OccurredAt        time.Time
}

// кафка-продьюсер для отправки доменных событий и сообщений в DLQ
type Producer struct {
	client         recordProducer
	eventsTopic    string
	dlqTopic       string
	produceTimeout time.Duration
	tracer         trace.Tracer
	propagator     propagation.TextMapPropagator
	metrics        producerMetrics
	logger         *slog.Logger
}

// создаём продьюсер и проверяем обязательные параметры подключения
func NewProducer(cfg ProducerConfig) (*Producer, error) {
	if len(cfg.Brokers) == 0 {
		return nil, errors.New("kafka brokers are required")
	}
	if cfg.EventsTopic == "" {
		return nil, errors.New("events topic is required")
	}
	if cfg.DLQTopic == "" {
		return nil, errors.New("dlq topic is required")
	}

	timeout := cfg.ProduceTimeout
	if timeout <= 0 {
		timeout = defaultProduceTimeout
	}

	client, err := kgo.NewClient(
		kgo.SeedBrokers(cfg.Brokers...),
		kgo.AllowAutoTopicCreation(),
		kgo.RecordDeliveryTimeout(timeout),
	)
	if err != nil {
		return nil, fmt.Errorf("create kafka producer client: %w", err)
	}

	return newProducerWithClient(client, cfg, timeout), nil
}

func newProducerWithClient(client recordProducer, cfg ProducerConfig, timeout time.Duration) *Producer {
	tracer := cfg.Tracer
	if tracer == nil {
		tracer = otel.Tracer("trip-service/kafka-producer")
	}
	propagator := cfg.Propagator
	if propagator == nil {
		propagator = propagation.TraceContext{}
	}
	return &Producer{
		client:         client,
		eventsTopic:    cfg.EventsTopic,
		dlqTopic:       cfg.DLQTopic,
		produceTimeout: timeout,
		tracer:         tracer,
		propagator:     propagator,
		metrics:        cfg.Metrics,
		logger:         cfg.Logger,
	}
}

// публикуем событие о завершении поездки с ключом trip_id и trace-контекстом в заголовках
func (p *Producer) PublishTripCompleted(ctx context.Context, event model.TripCompletedEvent) error {
	ctx, span := p.tracer.Start(
		ctx,
		"publish "+p.eventsTopic,
		trace.WithSpanKind(trace.SpanKindProducer),
		trace.WithAttributes(
			attribute.String("messaging.system", "kafka"),
			attribute.String("messaging.destination.name", p.eventsTopic),
			attribute.String("trip_id", event.TripID.String()),
			attribute.String("event_id", event.EventID.String()),
		),
	)
	defer span.End()

	payload, err := json.Marshal(event)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		if p.metrics != nil {
			p.metrics.IncEventPublished(ctx, event.EventType, "error")
		}
		return fmt.Errorf("marshal trip completed event: %w", err)
	}

	headers := []kgo.RecordHeader{
		{Key: headerEventType, Value: []byte(event.EventType)},
		{Key: headerEventID, Value: []byte(event.EventID.String())},
		{Key: headerContentType, Value: []byte(contentTypeJSON)},
	}
	p.propagator.Inject(ctx, &HeaderCarrier{Headers: &headers})

	rec := &kgo.Record{
		Topic:   p.eventsTopic,
		Key:     []byte(event.TripID.String()),
		Value:   payload,
		Headers: headers,
	}

	started := time.Now()
	pubCtx, cancel := context.WithTimeout(ctx, p.produceTimeout)
	defer cancel()

	err = p.client.ProduceSync(pubCtx, rec).FirstErr()
	elapsed := time.Since(started).Seconds()

	if p.metrics != nil {
		p.metrics.ObserveMessagingPublishDuration(ctx, elapsed, p.eventsTopic)
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		if p.metrics != nil {
			p.metrics.IncEventPublished(ctx, event.EventType, "error")
		}
		return fmt.Errorf("produce event to %s: %w", p.eventsTopic, err)
	}

	if p.metrics != nil {
		p.metrics.IncEventPublished(ctx, event.EventType, "ok")
	}
	return nil
}

// отправляем проблемное сообщение в DLQ как есть и дополняем его техническими заголовками причины
func (p *Producer) WriteDLQ(ctx context.Context, rec DLQRecord) error {
	ctx, span := p.tracer.Start(
		ctx,
		"publish "+p.dlqTopic,
		trace.WithSpanKind(trace.SpanKindProducer),
		trace.WithAttributes(
			attribute.String("messaging.system", "kafka"),
			attribute.String("messaging.destination.name", p.dlqTopic),
			attribute.String("dlq.reason", rec.Reason),
		),
	)
	defer span.End()

	occurredAt := rec.OccurredAt
	if occurredAt.IsZero() {
		occurredAt = time.Now().UTC()
	}

	headers := make([]kgo.RecordHeader, len(rec.Headers))
	copy(headers, rec.Headers)

	carrier := &HeaderCarrier{Headers: &headers}
	carrier.Set(dlqHeaderReason, rec.Reason)
	carrier.Set(dlqHeaderError, rec.Error)
	carrier.Set(dlqHeaderOriginalTopic, rec.OriginalTopic)
	carrier.Set(dlqHeaderOriginalPartition, strconv.FormatInt(int64(rec.OriginalPartition), 10))
	carrier.Set(dlqHeaderOriginalOffset, strconv.FormatInt(rec.OriginalOffset, 10))
	carrier.Set(dlqHeaderOccurredAt, occurredAt.UTC().Format(time.RFC3339Nano))
	p.propagator.Inject(ctx, carrier)

	out := &kgo.Record{
		Topic:   p.dlqTopic,
		Key:     rec.Key,
		Value:   rec.Value,
		Headers: headers,
	}

	started := time.Now()
	pubCtx, cancel := context.WithTimeout(ctx, p.produceTimeout)
	defer cancel()

	err := p.client.ProduceSync(pubCtx, out).FirstErr()
	if p.metrics != nil {
		p.metrics.ObserveMessagingPublishDuration(ctx, time.Since(started).Seconds(), p.dlqTopic)
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		if p.logger != nil {
			p.logger.ErrorContext(ctx, "failed to write message to dlq",
				"dlq_topic", p.dlqTopic,
				"original_topic", rec.OriginalTopic,
				"partition", rec.OriginalPartition,
				"offset", rec.OriginalOffset,
				"reason", rec.Reason,
				"error", err,
			)
		}
		return fmt.Errorf("produce record to dlq %s: %w", p.dlqTopic, err)
	}

	if p.logger != nil {
		p.logger.ErrorContext(ctx, "message sent to dlq",
			"dlq_topic", p.dlqTopic,
			"original_topic", rec.OriginalTopic,
			"partition", rec.OriginalPartition,
			"offset", rec.OriginalOffset,
			"reason", rec.Reason,
			"cause", rec.Error,
		)
	}
	return nil
}

// закрываем соединение продьюсера с брокером
func (p *Producer) Close() {
	if p != nil && p.client != nil {
		p.client.Close()
	}
}
