package push

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	pushv1 "github.com/aquamarine66/tripgo-course/internal/generated/push/v1"
)

const (
	kindMethodSendPush = "/tripgo.push.v1.PushService/SendPush"
)

// базовые ошибки grpc-гейтвея для явного различения отказов в логах и проверках
var (
	ErrUnavailable       = errors.New("push service unavailable")
	ErrDeadlineExceeded  = errors.New("push service deadline exceeded")
	ErrResourceExhausted = errors.New("push service rate limited")
	ErrUnexpectedStatus  = errors.New("push service unexpected status")
)

// ошибка вызова push-service с точным grpc-кодом и текстом ответа
type StatusError struct {
	Code codes.Code
	Msg  string
}

func (e *StatusError) Error() string {
	if e.Msg != "" {
		return fmt.Sprintf("push service grpc error (%s): %s", e.Code.String(), e.Msg)
	}
	return fmt.Sprintf("push service grpc error (%s)", e.Code.String())
}

func (e *StatusError) Unwrap() error {
	switch e.Code {
	case codes.Unavailable:
		return ErrUnavailable
	case codes.DeadlineExceeded:
		return ErrDeadlineExceeded
	case codes.ResourceExhausted:
		return ErrResourceExhausted
	default:
		return ErrUnexpectedStatus
	}
}

// наблюдатель длительности исходящих grpc-запросов
type clientMetrics interface {
	ObserveRPCClientDuration(ctx context.Context, seconds float64, method, statusCode string)
}

// настройки grpc-клиента push-service
type Config struct {
	Target         string
	Timeout        time.Duration
	TracerProvider trace.TracerProvider
	Propagator     propagation.TextMapPropagator
	Metrics        clientMetrics
	DialOptions    []grpc.DialOption
}

// grpc-гейтвей для отправки команд на устройство водителя через push-service
type Client struct {
	conn    *grpc.ClientConn
	client  pushv1.PushServiceClient
	timeout time.Duration
	metrics clientMetrics
}

// создаём долгоживущее grpc-соединение с инструментированием otelgrpc для сквозной трассировки
func New(cfg Config) (*Client, error) {
	target := strings.TrimSpace(cfg.Target)
	if target == "" {
		return nil, errors.New("push gateway target address is required")
	}
	if cfg.Timeout <= 0 {
		return nil, fmt.Errorf("push gateway timeout must be positive, got %s", cfg.Timeout)
	}

	otelOpts := []otelgrpc.Option{
		otelgrpc.WithMeterProvider(noop.NewMeterProvider()),
	}
	if cfg.TracerProvider != nil {
		otelOpts = append(otelOpts, otelgrpc.WithTracerProvider(cfg.TracerProvider))
	}
	if cfg.Propagator != nil {
		otelOpts = append(otelOpts, otelgrpc.WithPropagators(cfg.Propagator))
	}

	dialOpts := make([]grpc.DialOption, 0, 2+len(cfg.DialOptions))
	dialOpts = append(dialOpts,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithStatsHandler(otelgrpc.NewClientHandler(otelOpts...)),
	)
	dialOpts = append(dialOpts, cfg.DialOptions...)

	conn, err := grpc.NewClient(target, dialOpts...)
	if err != nil {
		return nil, fmt.Errorf("create push grpc client: %w", err)
	}

	return &Client{
		conn:    conn,
		client:  pushv1.NewPushServiceClient(conn),
		timeout: cfg.Timeout,
		metrics: cfg.Metrics,
	}, nil
}

// отправляем команду REQUEST_POSITION водителю для указанной поездки с таймаутом PUSH_REQUEST_TIMEOUT
func (c *Client) RequestPosition(ctx context.Context, tripID, driverID uuid.UUID) error {
	reqCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	req := &pushv1.SendPushRequest{
		RequestId:   uuid.NewString(),
		RecipientId: driverID.String(),
		Kind:        pushv1.PushKind_PUSH_KIND_REQUEST_POSITION,
		Data: map[string]string{
			"trip_id": tripID.String(),
		},
	}

	started := time.Now()
	_, err := c.client.SendPush(reqCtx, req)
	dur := time.Since(started).Seconds()

	st := status.Convert(err)
	if c.metrics != nil {
		c.metrics.ObserveRPCClientDuration(ctx, dur, kindMethodSendPush, st.Code().String())
	}

	if err == nil {
		return nil
	}

	return &StatusError{
		Code: st.Code(),
		Msg:  st.Message(),
	}
}

// закрываем grpc-соединение при остановке сервиса
func (c *Client) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close()
}
