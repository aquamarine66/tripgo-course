package telemetry

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const (
	attrResult         = "result"
	attrRPCMethod      = "rpc.method"
	attrRPCStatusCode  = "rpc.grpc.status_code"
	attrMsgDestination = "messaging.destination.name"
	attrEventType      = "event_type"
)

// все метрики сервиса по каталогу observability.md
type Metrics struct {
	HTTPRequestDuration metric.Float64Histogram
	HTTPActiveRequests  metric.Int64UpDownCounter
	TripsCreated        metric.Int64Counter
	TripsCompleted      metric.Int64Counter

	PositionsSaved          metric.Int64Counter
	StaleChecks             metric.Int64Counter
	PositionQueueSize       metric.Int64Gauge
	PositionWorkersActive   metric.Int64Gauge
	PositionRequests        metric.Int64Counter
	PositionRequestDuration metric.Float64Histogram

	RPCServerDuration        metric.Float64Histogram
	RPCClientDuration        metric.Float64Histogram
	MessagingPublishDuration metric.Float64Histogram
	EventsPublished          metric.Int64Counter
	CommandsConsumed         metric.Int64Counter
	ConsumerLag              metric.Int64Gauge
}

// регистрируем все метрики сервиса в переданном meter
func NewMetrics(meter metric.Meter) (*Metrics, error) {
	reqDuration, err := meter.Float64Histogram(
		"http.server.request.duration",
		metric.WithUnit("s"),
		metric.WithDescription("Duration of inbound HTTP requests in seconds"),
	)
	if err != nil {
		return nil, fmt.Errorf("create http.server.request.duration: %w", err)
	}

	activeReqs, err := meter.Int64UpDownCounter(
		"http.server.active_requests",
		metric.WithUnit("{request}"),
		metric.WithDescription("Number of in-flight HTTP requests"),
	)
	if err != nil {
		return nil, fmt.Errorf("create http.server.active_requests: %w", err)
	}

	tripsCreated, err := meter.Int64Counter(
		"tripgo.trips.created",
		metric.WithUnit("{trip}"),
		metric.WithDescription("Total number of created trips"),
	)
	if err != nil {
		return nil, fmt.Errorf("create tripgo.trips.created: %w", err)
	}

	tripsCompleted, err := meter.Int64Counter(
		"tripgo.trips.completed",
		metric.WithUnit("{trip}"),
		metric.WithDescription("Total number of completed trips"),
	)
	if err != nil {
		return nil, fmt.Errorf("create tripgo.trips.completed: %w", err)
	}

	positionsSaved, err := meter.Int64Counter(
		"tripgo.positions.saved",
		metric.WithUnit("{position}"),
		metric.WithDescription("Total number of saved trip positions"),
	)
	if err != nil {
		return nil, fmt.Errorf("create tripgo.positions.saved: %w", err)
	}

	staleChecks, err := meter.Int64Counter(
		"tripgo.stale_checks",
		metric.WithUnit("{check}"),
		metric.WithDescription("Outcomes of stale trip checks during scans"),
	)
	if err != nil {
		return nil, fmt.Errorf("create tripgo.stale_checks: %w", err)
	}

	queueSize, err := meter.Int64Gauge(
		"tripgo.position_requests.queue.size",
		metric.WithUnit("{task}"),
		metric.WithDescription("Current number of tasks waiting in the position request queue"),
	)
	if err != nil {
		return nil, fmt.Errorf("create tripgo.position_requests.queue.size: %w", err)
	}

	workersActive, err := meter.Int64Gauge(
		"tripgo.position_requests.workers.active",
		metric.WithUnit("{worker}"),
		metric.WithDescription("Current number of busy position request workers"),
	)
	if err != nil {
		return nil, fmt.Errorf("create tripgo.position_requests.workers.active: %w", err)
	}

	posRequests, err := meter.Int64Counter(
		"tripgo.position_requests",
		metric.WithUnit("{request}"),
		metric.WithDescription("Total number of position request attempts by outcome"),
	)
	if err != nil {
		return nil, fmt.Errorf("create tripgo.position_requests: %w", err)
	}

	posReqDuration, err := meter.Float64Histogram(
		"tripgo.position_requests.duration",
		metric.WithUnit("s"),
		metric.WithDescription("Duration of Push Service position requests in seconds"),
	)
	if err != nil {
		return nil, fmt.Errorf("create tripgo.position_requests.duration: %w", err)
	}

	rpcServerDuration, err := meter.Float64Histogram(
		"rpc.server.duration",
		metric.WithUnit("s"),
		metric.WithDescription("Duration of inbound gRPC calls in seconds"),
	)
	if err != nil {
		return nil, fmt.Errorf("create rpc.server.duration: %w", err)
	}

	rpcClientDuration, err := meter.Float64Histogram(
		"rpc.client.duration",
		metric.WithUnit("s"),
		metric.WithDescription("Duration of outbound gRPC calls in seconds"),
	)
	if err != nil {
		return nil, fmt.Errorf("create rpc.client.duration: %w", err)
	}

	messagingPublishDuration, err := meter.Float64Histogram(
		"messaging.publish.duration",
		metric.WithUnit("s"),
		metric.WithDescription("Duration of Kafka publish operations in seconds"),
	)
	if err != nil {
		return nil, fmt.Errorf("create messaging.publish.duration: %w", err)
	}

	eventsPublished, err := meter.Int64Counter(
		"tripgo.events.published",
		metric.WithUnit("{event}"),
		metric.WithDescription("Total number of published domain events by type and result"),
	)
	if err != nil {
		return nil, fmt.Errorf("create tripgo.events.published: %w", err)
	}

	commandsConsumed, err := meter.Int64Counter(
		"tripgo.commands.consumed",
		metric.WithUnit("{command}"),
		metric.WithDescription("Total number of consumed commands by processing outcome"),
	)
	if err != nil {
		return nil, fmt.Errorf("create tripgo.commands.consumed: %w", err)
	}

	consumerLag, err := meter.Int64Gauge(
		"tripgo.consumer.lag",
		metric.WithUnit("{message}"),
		metric.WithDescription("Current consumer group lag across assigned topic partitions"),
	)
	if err != nil {
		return nil, fmt.Errorf("create tripgo.consumer.lag: %w", err)
	}

	return &Metrics{
		HTTPRequestDuration:      reqDuration,
		HTTPActiveRequests:       activeReqs,
		TripsCreated:             tripsCreated,
		TripsCompleted:           tripsCompleted,
		PositionsSaved:           positionsSaved,
		StaleChecks:              staleChecks,
		PositionQueueSize:        queueSize,
		PositionWorkersActive:    workersActive,
		PositionRequests:         posRequests,
		PositionRequestDuration:  posReqDuration,
		RPCServerDuration:        rpcServerDuration,
		RPCClientDuration:        rpcClientDuration,
		MessagingPublishDuration: messagingPublishDuration,
		EventsPublished:          eventsPublished,
		CommandsConsumed:         commandsConsumed,
		ConsumerLag:              consumerLag,
	}, nil
}

// увеличиваем счётчик созданных поездок
func (m *Metrics) IncTripCreated(ctx context.Context) {
	if m == nil {
		return
	}
	m.TripsCreated.Add(ctx, 1)
}

// увеличиваем счётчик завершённых поездок
func (m *Metrics) IncTripCompleted(ctx context.Context) {
	if m == nil {
		return
	}
	m.TripsCompleted.Add(ctx, 1)
}

// увеличиваем счётчик сохранённых координат
func (m *Metrics) IncPositionSaved(ctx context.Context) {
	if m == nil {
		return
	}
	m.PositionsSaved.Add(ctx, 1)
}

// фиксируем исход постановки устаревшей поездки в очередь: queued, duplicate или dropped
func (m *Metrics) IncStaleCheck(ctx context.Context, result string) {
	if m == nil {
		return
	}
	m.StaleChecks.Add(ctx, 1, metric.WithAttributes(attribute.String(attrResult, result)))
}

// обновляем текущий размер очереди опроса
func (m *Metrics) SetPositionQueueSize(ctx context.Context, size int64) {
	if m == nil {
		return
	}
	m.PositionQueueSize.Record(ctx, size)
}

// обновляем число занятых воркеров пула
func (m *Metrics) SetPositionWorkersActive(ctx context.Context, active int64) {
	if m == nil {
		return
	}
	m.PositionWorkersActive.Record(ctx, active)
}

// фиксируем результат попытки запросить координату: success, error или cancelled
func (m *Metrics) IncPositionRequest(ctx context.Context, result string) {
	if m == nil {
		return
	}
	m.PositionRequests.Add(ctx, 1, metric.WithAttributes(attribute.String(attrResult, result)))
}

// записываем длительность вызова push-сервиса
func (m *Metrics) ObservePositionRequestDuration(ctx context.Context, seconds float64, result string) {
	if m == nil {
		return
	}
	m.PositionRequestDuration.Record(ctx, seconds, metric.WithAttributes(attribute.String(attrResult, result)))
}

// записываем длительность входящего grpc-запроса
func (m *Metrics) ObserveRPCServerDuration(ctx context.Context, seconds float64, method, statusCode string) {
	if m == nil {
		return
	}
	m.RPCServerDuration.Record(ctx, seconds, metric.WithAttributes(
		attribute.String(attrRPCMethod, method),
		attribute.String(attrRPCStatusCode, statusCode),
	))
}

// записываем длительность исходящего grpc-вызова
func (m *Metrics) ObserveRPCClientDuration(ctx context.Context, seconds float64, method, statusCode string) {
	if m == nil {
		return
	}
	m.RPCClientDuration.Record(ctx, seconds, metric.WithAttributes(
		attribute.String(attrRPCMethod, method),
		attribute.String(attrRPCStatusCode, statusCode),
	))
}

// записываем длительность публикации сообщения в топик брокера
func (m *Metrics) ObserveMessagingPublishDuration(ctx context.Context, seconds float64, destination string) {
	if m == nil {
		return
	}
	m.MessagingPublishDuration.Record(ctx, seconds, metric.WithAttributes(
		attribute.String(attrMsgDestination, destination),
	))
}

// увеличиваем счётчик опубликованных событий (ok или error)
func (m *Metrics) IncEventPublished(ctx context.Context, eventType, result string) {
	if m == nil {
		return
	}
	m.EventsPublished.Add(ctx, 1, metric.WithAttributes(
		attribute.String(attrEventType, eventType),
		attribute.String(attrResult, result),
	))
}

// увеличиваем счётчик обработанных команд (ok, duplicate или dlq)
func (m *Metrics) IncCommandConsumed(ctx context.Context, result string) {
	if m == nil {
		return
	}
	m.CommandsConsumed.Add(ctx, 1, metric.WithAttributes(attribute.String(attrResult, result)))
}

// обновляем текущий лаг консьюмер-группы по топику команд
func (m *Metrics) SetConsumerLag(ctx context.Context, lag int64) {
	if m == nil {
		return
	}
	m.ConsumerLag.Record(ctx, lag)
}
