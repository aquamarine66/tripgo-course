package push_test

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/aquamarine66/tripgo-course/internal/gateway/push"
	pushv1 "github.com/aquamarine66/tripgo-course/internal/generated/push/v1"
)

type stubPushServer struct {
	pushv1.UnimplementedPushServiceServer
	fn func(ctx context.Context, req *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error)
}

func (s *stubPushServer) SendPush(ctx context.Context, req *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error) {
	return s.fn(ctx, req)
}

type recordedMetric struct {
	method     string
	statusCode string
}

type spyMetrics struct {
	mu      sync.Mutex
	records []recordedMetric
}

func (m *spyMetrics) ObserveRPCClientDuration(_ context.Context, _ float64, method, statusCode string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.records = append(m.records, recordedMetric{method: method, statusCode: statusCode})
}

func (m *spyMetrics) last() recordedMetric {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.records[len(m.records)-1]
}

func startBufConnPushServer(t *testing.T, srv pushv1.PushServiceServer) *bufconn.Listener {
	t.Helper()

	lis := bufconn.Listen(1 << 20)
	grpcSrv := grpc.NewServer()
	pushv1.RegisterPushServiceServer(grpcSrv, srv)

	go func() {
		_ = grpcSrv.Serve(lis)
	}()
	t.Cleanup(func() {
		grpcSrv.Stop()
		_ = lis.Close()
	})
	return lis
}

func newTestClient(t *testing.T, lis *bufconn.Listener, timeout time.Duration, m *spyMetrics, tp *sdktrace.TracerProvider) *push.Client {
	t.Helper()

	cfg := push.Config{
		Target:     "passthrough:///bufnet",
		Timeout:    timeout,
		Metrics:    m,
		Propagator: propagation.TraceContext{},
		DialOptions: []grpc.DialOption{
			grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
				return lis.DialContext(ctx)
			}),
		},
	}
	if tp != nil {
		cfg.TracerProvider = tp
	}

	c, err := push.New(cfg)
	if err != nil {
		t.Fatalf("push.New() error: %v", err)
	}
	t.Cleanup(func() {
		_ = c.Close()
	})
	return c
}

func TestClient_RequestPosition_SuccessAndTracePropagation(t *testing.T) {
	t.Parallel()

	tripID := uuid.New()
	driverID := uuid.New()

	var (
		gotReq    *pushv1.SendPushRequest
		gotTraceP string
	)
	lis := startBufConnPushServer(t, &stubPushServer{
		fn: func(ctx context.Context, req *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error) {
			gotReq = req
			if md, ok := metadata.FromIncomingContext(ctx); ok {
				vals := md.Get("traceparent")
				if len(vals) > 0 {
					gotTraceP = vals[0]
				}
			}
			return &pushv1.SendPushResponse{
				MessageId:  "msg-1",
				AcceptedAt: timestamppb.Now(),
			}, nil
		},
	})

	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	t.Cleanup(func() { _ = tp.Shutdown(t.Context()) })

	m := &spyMetrics{}
	client := newTestClient(t, lis, time.Second, m, tp)

	ctx, span := tp.Tracer("test").Start(t.Context(), "parent-op")
	defer span.End()

	if err := client.RequestPosition(ctx, tripID, driverID); err != nil {
		t.Fatalf("RequestPosition() error: %v", err)
	}

	if gotReq.GetRecipientId() != driverID.String() {
		t.Fatalf("RecipientId=%q, want %q", gotReq.GetRecipientId(), driverID.String())
	}
	if gotReq.GetKind() != pushv1.PushKind_PUSH_KIND_REQUEST_POSITION {
		t.Fatalf("Kind=%v, want REQUEST_POSITION", gotReq.GetKind())
	}
	if gotReq.GetData()["trip_id"] != tripID.String() {
		t.Fatalf("data.trip_id=%q, want %q", gotReq.GetData()["trip_id"], tripID.String())
	}
	if gotTraceP == "" {
		t.Fatal("expected W3C traceparent header to be propagated in gRPC metadata")
	}

	rec := m.last()
	if rec.method != "/tripgo.push.v1.PushService/SendPush" || rec.statusCode != codes.OK.String() {
		t.Fatalf("unexpected metric: %+v", rec)
	}
}

func TestClient_RequestPosition_DistinguishesErrorCodes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		grpcCode codes.Code
		wantErr  error
	}{
		{
			name:     "unavailable",
			grpcCode: codes.Unavailable,
			wantErr:  push.ErrUnavailable,
		},
		{
			name:     "resource exhausted",
			grpcCode: codes.ResourceExhausted,
			wantErr:  push.ErrResourceExhausted,
		},
		{
			name:     "deadline exceeded",
			grpcCode: codes.DeadlineExceeded,
			wantErr:  push.ErrDeadlineExceeded,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			lis := startBufConnPushServer(t, &stubPushServer{
				fn: func(_ context.Context, _ *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error) {
					return nil, status.Error(tc.grpcCode, "simulated error")
				},
			})

			m := &spyMetrics{}
			client := newTestClient(t, lis, time.Second, m, nil)

			err := client.RequestPosition(t.Context(), uuid.New(), uuid.New())
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("expected errors.Is(err, %v), got %v", tc.wantErr, err)
			}
			if rec := m.last(); rec.statusCode != tc.grpcCode.String() {
				t.Fatalf("metric statusCode=%q, want %q", rec.statusCode, tc.grpcCode.String())
			}
		})
	}
}

func TestClient_RequestPosition_AppliesTimeout(t *testing.T) {
	t.Parallel()

	lis := startBufConnPushServer(t, &stubPushServer{
		fn: func(ctx context.Context, _ *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error) {
			<-ctx.Done()
			return nil, status.FromContextError(ctx.Err()).Err()
		},
	})

	m := &spyMetrics{}
	client := newTestClient(t, lis, 40*time.Millisecond, m, nil)

	err := client.RequestPosition(t.Context(), uuid.New(), uuid.New())
	if !errors.Is(err, push.ErrDeadlineExceeded) {
		t.Fatalf("expected ErrDeadlineExceeded on timeout, got %v", err)
	}
}
