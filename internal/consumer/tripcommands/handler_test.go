package tripcommands_test

import (
	"context"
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
	"go.uber.org/mock/gomock"

	"github.com/aquamarine66/tripgo-course/internal/consumer/tripcommands"
	domaintrip "github.com/aquamarine66/tripgo-course/internal/domain/trip"
	"github.com/aquamarine66/tripgo-course/internal/infra/kafka"
	"github.com/aquamarine66/tripgo-course/internal/model"
	"github.com/aquamarine66/tripgo-course/internal/usecase/trip/createfromcommand"
)

const testCommandsTopic = "trip.commands.v1"

func TestHandler_ValidCommandWithUnknownFieldsAndTraceContext(t *testing.T) {
	ctrl := gomock.NewController(t)
	uc := NewMockcreateFromCommandUseCase(ctrl)
	dlq := NewMockdlqWriter(ctrl)
	metrics := NewMockcommandMetrics(ctrl)

	tp := sdktrace.NewTracerProvider()
	defer func() { _ = tp.Shutdown(context.Background()) }()

	handler := tripcommands.New(
		uc,
		dlq,
		metrics,
		tp.Tracer("test"),
		propagation.TraceContext{},
		slog.New(slog.NewTextHandler(io.Discard, nil)),
	)

	cmdID := uuid.New()
	userID := uuid.New()
	driverID := uuid.New()
	tripID := uuid.New()
	traceID, err := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	require.NoError(t, err)

	payload := []byte(`{
		"command_id": "` + cmdID.String() + `",
		"user_id": "` + userID.String() + `",
		"driver_id": "` + driverID.String() + `",
		"start_point": {"latitude": 59.9398, "longitude": 30.3146},
		"end_point": {"latitude": 59.9290, "longitude": 30.3626},
		"price": 1450,
		"issued_at": "2026-08-24T12:00:00Z",
		"extra_future_field": "must be ignored"
	}`)

	rec := &kgo.Record{
		Topic:     testCommandsTopic,
		Partition: 1,
		Offset:    42,
		Key:       []byte(driverID.String()),
		Value:     payload,
		Headers: []kgo.RecordHeader{
			{Key: "content-type", Value: []byte("application/json")},
			{Key: "traceparent", Value: []byte("00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")},
		},
	}

	uc.EXPECT().
		Execute(gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, cmd model.CreateTripCommand) (createfromcommand.Result, error) {
			require.Equal(t, cmdID, cmd.CommandID)
			require.Equal(t, userID, cmd.UserID)
			require.Equal(t, driverID, cmd.DriverID)
			require.Equal(t, int64(1450), cmd.Price)
			require.Equal(t, traceID, trace.SpanContextFromContext(ctx).TraceID())
			return createfromcommand.Result{
				Trip: &model.Trip{ID: tripID, DriverID: driverID},
			}, nil
		})
	metrics.EXPECT().IncCommandConsumed(gomock.Any(), "ok")

	err = handler.Handle(context.Background(), rec)
	require.NoError(t, err)
}

func TestHandler_DuplicateCommandRecordsDuplicateMetric(t *testing.T) {
	ctrl := gomock.NewController(t)
	uc := NewMockcreateFromCommandUseCase(ctrl)
	dlq := NewMockdlqWriter(ctrl)
	metrics := NewMockcommandMetrics(ctrl)

	handler := tripcommands.New(uc, dlq, metrics, nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))

	cmdID := uuid.New()
	userID := uuid.New()
	driverID := uuid.New()
	payload := []byte(`{
		"command_id": "` + cmdID.String() + `",
		"user_id": "` + userID.String() + `",
		"driver_id": "` + driverID.String() + `",
		"start_point": {"latitude": 55.75, "longitude": 37.61},
		"end_point": {"latitude": 55.76, "longitude": 37.62},
		"price": 900,
		"issued_at": "2026-08-24T12:00:00Z"
	}`)

	rec := &kgo.Record{
		Topic:     testCommandsTopic,
		Partition: 0,
		Offset:    7,
		Key:       []byte(driverID.String()),
		Value:     payload,
	}

	uc.EXPECT().Execute(gomock.Any(), gomock.Any()).Return(createfromcommand.Result{Duplicate: true}, nil)
	metrics.EXPECT().IncCommandConsumed(gomock.Any(), "duplicate")

	err := handler.Handle(context.Background(), rec)
	require.NoError(t, err)
}

func TestHandler_InvalidAndFailedCommandsGoToDLQ(t *testing.T) {
	tests := []struct {
		name           string
		payload        string
		setupUC        func(uc *MockcreateFromCommandUseCase)
		expectedReason string
	}{
		{
			name:           "broken json",
			payload:        `{"command_id":`,
			expectedReason: "invalid_payload",
		},
		{
			name: "missing required price",
			payload: `{
				"command_id": "` + uuid.NewString() + `",
				"user_id": "` + uuid.NewString() + `",
				"driver_id": "` + uuid.NewString() + `",
				"start_point": {"latitude": 55.75, "longitude": 37.61},
				"end_point": {"latitude": 55.76, "longitude": 37.62},
				"issued_at": "2026-08-24T12:00:00Z"
			}`,
			expectedReason: "invalid_payload",
		},
		{
			name: "driver busy goes to dlq",
			payload: `{
				"command_id": "` + uuid.NewString() + `",
				"user_id": "` + uuid.NewString() + `",
				"driver_id": "` + uuid.NewString() + `",
				"start_point": {"latitude": 55.75, "longitude": 37.61},
				"end_point": {"latitude": 55.76, "longitude": 37.62},
				"price": 500,
				"issued_at": "2026-08-24T12:00:00Z"
			}`,
			setupUC: func(uc *MockcreateFromCommandUseCase) {
				uc.EXPECT().Execute(gomock.Any(), gomock.Any()).Return(createfromcommand.Result{}, domaintrip.ErrDriverBusy)
			},
			expectedReason: "driver_busy",
		},
		{
			name: "transient storage failure also goes to dlq",
			payload: `{
				"command_id": "` + uuid.NewString() + `",
				"user_id": "` + uuid.NewString() + `",
				"driver_id": "` + uuid.NewString() + `",
				"start_point": {"latitude": 55.75, "longitude": 37.61},
				"end_point": {"latitude": 55.76, "longitude": 37.62},
				"price": 500,
				"issued_at": "2026-08-24T12:00:00Z"
			}`,
			setupUC: func(uc *MockcreateFromCommandUseCase) {
				uc.EXPECT().Execute(gomock.Any(), gomock.Any()).Return(createfromcommand.Result{}, errors.New("connection reset"))
			},
			expectedReason: "processing_error",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			uc := NewMockcreateFromCommandUseCase(ctrl)
			dlq := NewMockdlqWriter(ctrl)
			metrics := NewMockcommandMetrics(ctrl)

			if tc.setupUC != nil {
				tc.setupUC(uc)
			}

			rec := &kgo.Record{
				Topic:     testCommandsTopic,
				Partition: 2,
				Offset:    15,
				Key:       []byte("driver-key"),
				Value:     []byte(tc.payload),
			}

			dlq.EXPECT().
				WriteDLQ(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, dlqRec kafka.DLQRecord) error {
					require.Equal(t, "trip.commands.v1", dlqRec.OriginalTopic)
					require.Equal(t, int32(2), dlqRec.OriginalPartition)
					require.Equal(t, int64(15), dlqRec.OriginalOffset)
					require.Equal(t, []byte("driver-key"), dlqRec.Key)
					require.Equal(t, []byte(tc.payload), dlqRec.Value)
					require.Equal(t, tc.expectedReason, dlqRec.Reason)
					require.NotEmpty(t, dlqRec.Error)
					require.WithinDuration(t, time.Now().UTC(), dlqRec.OccurredAt, 5*time.Second)
					return nil
				})
			metrics.EXPECT().IncCommandConsumed(gomock.Any(), "dlq")

			handler := tripcommands.New(uc, dlq, metrics, nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
			err := handler.Handle(context.Background(), rec)
			require.NoError(t, err)
		})
	}
}
