package grpcserver

import (
	"context"
	"log/slog"

	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"

	tripv1 "github.com/aquamarine66/tripgo-course/internal/generated/trip/v1"
	"github.com/aquamarine66/tripgo-course/internal/grpc/interceptor"
	grpcaddpos "github.com/aquamarine66/tripgo-course/internal/grpc/trip/addposition"
	grpccreate "github.com/aquamarine66/tripgo-course/internal/grpc/trip/create"
	grpcfinish "github.com/aquamarine66/tripgo-course/internal/grpc/trip/finish"
	grpcget "github.com/aquamarine66/tripgo-course/internal/grpc/trip/get"
	grpclistpos "github.com/aquamarine66/tripgo-course/internal/grpc/trip/listpositions"
	grpcwatch "github.com/aquamarine66/tripgo-course/internal/grpc/trip/watchpositions"
)

type serverMetrics interface {
	ObserveRPCServerDuration(ctx context.Context, seconds float64, method, statusCode string)
}

// зависимости для сборки grpc-сервера поездок
type Config struct {
	TracerProvider        trace.TracerProvider
	Propagator            propagation.TextMapPropagator
	Metrics               serverMetrics
	Logger                *slog.Logger
	CreateHandler         *grpccreate.Handler
	GetHandler            *grpcget.Handler
	FinishHandler         *grpcfinish.Handler
	AddPositionHandler    *grpcaddpos.Handler
	ListPositionsHandler  *grpclistpos.Handler
	WatchPositionsHandler *grpcwatch.Handler
}

type tripServiceServer struct {
	tripv1.UnimplementedTripServiceServer
	create         *grpccreate.Handler
	get            *grpcget.Handler
	finish         *grpcfinish.Handler
	addPosition    *grpcaddpos.Handler
	listPositions  *grpclistpos.Handler
	watchPositions *grpcwatch.Handler
}

// собираем grpc-сервер со всеми ручками TripService, health-проверкой, reflection и interceptor-ами
func New(cfg Config) (*grpc.Server, *health.Server) {
	otelOpts := []otelgrpc.Option{
		// отключаем встроенные метрики otelgrpc и пишем свои по согласованным именам курса
		otelgrpc.WithMeterProvider(noop.NewMeterProvider()),
	}
	if cfg.TracerProvider != nil {
		otelOpts = append(otelOpts, otelgrpc.WithTracerProvider(cfg.TracerProvider))
	}
	if cfg.Propagator != nil {
		otelOpts = append(otelOpts, otelgrpc.WithPropagators(cfg.Propagator))
	} else {
		otelOpts = append(otelOpts, otelgrpc.WithPropagators(propagation.TraceContext{}))
	}

	srv := grpc.NewServer(
		grpc.StatsHandler(otelgrpc.NewServerHandler(otelOpts...)),
		grpc.ChainUnaryInterceptor(
			interceptor.MetricsUnary(cfg.Metrics),
			interceptor.LoggingUnary(cfg.Logger),
			interceptor.RecoverUnary(cfg.Logger),
		),
		grpc.ChainStreamInterceptor(
			interceptor.MetricsStream(cfg.Metrics),
			interceptor.LoggingStream(cfg.Logger),
			interceptor.RecoverStream(cfg.Logger),
		),
	)

	tripv1.RegisterTripServiceServer(srv, &tripServiceServer{
		create:         cfg.CreateHandler,
		get:            cfg.GetHandler,
		finish:         cfg.FinishHandler,
		addPosition:    cfg.AddPositionHandler,
		listPositions:  cfg.ListPositionsHandler,
		watchPositions: cfg.WatchPositionsHandler,
	})

	healthSrv := health.NewServer()
	healthSrv.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
	healthSrv.SetServingStatus(tripv1.TripService_ServiceDesc.ServiceName, healthpb.HealthCheckResponse_SERVING)
	healthpb.RegisterHealthServer(srv, healthSrv)

	reflection.Register(srv)

	return srv, healthSrv
}

func (s *tripServiceServer) CreateTrip(ctx context.Context, req *tripv1.CreateTripRequest) (*tripv1.Trip, error) {
	return s.create.Handle(ctx, req)
}

func (s *tripServiceServer) GetTrip(ctx context.Context, req *tripv1.GetTripRequest) (*tripv1.Trip, error) {
	return s.get.Handle(ctx, req)
}

func (s *tripServiceServer) FinishTrip(ctx context.Context, req *tripv1.FinishTripRequest) (*tripv1.Trip, error) {
	return s.finish.Handle(ctx, req)
}

func (s *tripServiceServer) AddPosition(ctx context.Context, req *tripv1.AddPositionRequest) (*tripv1.Position, error) {
	return s.addPosition.Handle(ctx, req)
}

func (s *tripServiceServer) ListPositions(ctx context.Context, req *tripv1.ListPositionsRequest) (*tripv1.ListPositionsResponse, error) {
	return s.listPositions.Handle(ctx, req)
}

func (s *tripServiceServer) WatchTripPositions(
	req *tripv1.WatchTripPositionsRequest,
	stream grpc.ServerStreamingServer[tripv1.Position],
) error {
	return s.watchPositions.Handle(req, stream)
}
