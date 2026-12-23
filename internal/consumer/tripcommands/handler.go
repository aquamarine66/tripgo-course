package tripcommands

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	domaintrip "github.com/aquamarine66/tripgo-course/internal/domain/trip"
	"github.com/aquamarine66/tripgo-course/internal/infra/kafka"
)

const (
	resultOK        = "ok"
	resultDuplicate = "duplicate"
	resultDLQ       = "dlq"
)

// обработчик команд создания поездки из топика trip.commands.v1
type Handler struct {
	useCase    createFromCommandUseCase
	dlq        dlqWriter
	metrics    commandMetrics
	tracer     trace.Tracer
	propagator propagation.TextMapPropagator
	logger     *slog.Logger
	now        func() time.Time
}

// собираем обработчик входящих команд из кафки
func New(
	uc createFromCommandUseCase,
	dlq dlqWriter,
	metrics commandMetrics,
	tracer trace.Tracer,
	propagator propagation.TextMapPropagator,
	logger *slog.Logger,
) *Handler {
	if tracer == nil {
		tracer = otel.Tracer("trip-service/tripcommands-consumer")
	}
	if propagator == nil {
		propagator = propagation.TraceContext{}
	}
	return &Handler{
		useCase:    uc,
		dlq:        dlq,
		metrics:    metrics,
		tracer:     tracer,
		propagator: propagator,
		logger:     logger,
		now: func() time.Time {
			return time.Now().UTC()
		},
	}
}

// обрабатываем одну команду; ошибки валидации, домена и базы без ретраев отправляем в DLQ
func (h *Handler) Handle(ctx context.Context, rec *kgo.Record) error {
	if rec == nil {
		return errors.New("kafka record is nil")
	}

	headers := rec.Headers
	ctx = h.propagator.Extract(ctx, &kafka.HeaderCarrier{Headers: &headers})

	ctx, span := h.tracer.Start(
		ctx,
		"consume "+rec.Topic,
		trace.WithSpanKind(trace.SpanKindConsumer),
		trace.WithAttributes(
			attribute.String("messaging.system", "kafka"),
			attribute.String("messaging.destination.name", rec.Topic),
			attribute.Int64("messaging.kafka.partition", int64(rec.Partition)),
			attribute.Int64("messaging.kafka.offset", rec.Offset),
		),
	)
	defer span.End()

	cmd, err := decodeCreateTripCommand(rec.Value)
	if err != nil {
		return h.sendToDLQ(ctx, span, rec, "invalid_payload", err)
	}

	span.SetAttributes(
		attribute.String("command_id", cmd.CommandID.String()),
		attribute.String("driver_id", cmd.DriverID.String()),
	)

	res, err := h.useCase.Execute(ctx, cmd)
	if err != nil {
		return h.sendToDLQ(ctx, span, rec, classifyError(err), err)
	}

	if res.Duplicate {
		if h.metrics != nil {
			h.metrics.IncCommandConsumed(ctx, resultDuplicate)
		}
		if h.logger != nil {
			h.logger.InfoContext(ctx, "duplicate create trip command skipped",
				"command_id", cmd.CommandID.String(),
				"topic", rec.Topic,
				"partition", rec.Partition,
				"offset", rec.Offset,
			)
		}
		return nil
	}

	if h.metrics != nil {
		h.metrics.IncCommandConsumed(ctx, resultOK)
	}
	if h.logger != nil {
		h.logger.InfoContext(ctx, "trip created from command",
			"command_id", cmd.CommandID.String(),
			"trip_id", res.Trip.ID.String(),
			"driver_id", cmd.DriverID.String(),
		)
	}
	return nil
}

func (h *Handler) sendToDLQ(
	ctx context.Context,
	span trace.Span,
	rec *kgo.Record,
	reason string,
	cause error,
) error {
	span.RecordError(cause)
	span.SetStatus(codes.Error, cause.Error())

	if h.dlq == nil {
		return cause
	}

	dlqRec := kafka.DLQRecord{
		OriginalTopic:     rec.Topic,
		OriginalPartition: rec.Partition,
		OriginalOffset:    rec.Offset,
		Key:               rec.Key,
		Value:             rec.Value,
		Headers:           rec.Headers,
		Reason:            reason,
		Error:             cause.Error(),
		OccurredAt:        h.now(),
	}
	if err := h.dlq.WriteDLQ(ctx, dlqRec); err != nil {
		return fmt.Errorf("write command to dlq (%s): %w", reason, err)
	}

	if h.metrics != nil {
		h.metrics.IncCommandConsumed(ctx, resultDLQ)
	}
	return nil
}

func classifyError(err error) string {
	var valErr *domaintrip.ValidationError
	switch {
	case errors.As(err, &valErr):
		return "validation_error"
	case errors.Is(err, domaintrip.ErrDriverBusy):
		return "driver_busy"
	default:
		return "processing_error"
	}
}
