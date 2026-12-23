package grpcserver

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/goleak"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	reflectionpb "google.golang.org/grpc/reflection/grpc_reflection_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/timestamppb"

	domaintrip "github.com/aquamarine66/tripgo-course/internal/domain/trip"
	tripv1 "github.com/aquamarine66/tripgo-course/internal/generated/trip/v1"
	grpcaddpos "github.com/aquamarine66/tripgo-course/internal/grpc/trip/addposition"
	grpccreate "github.com/aquamarine66/tripgo-course/internal/grpc/trip/create"
	grpcfinish "github.com/aquamarine66/tripgo-course/internal/grpc/trip/finish"
	grpcget "github.com/aquamarine66/tripgo-course/internal/grpc/trip/get"
	grpclistpos "github.com/aquamarine66/tripgo-course/internal/grpc/trip/listpositions"
	grpcwatch "github.com/aquamarine66/tripgo-course/internal/grpc/trip/watchpositions"
	"github.com/aquamarine66/tripgo-course/internal/model"
	"github.com/aquamarine66/tripgo-course/internal/stream/positions"
	"github.com/aquamarine66/tripgo-course/internal/usecase/trip/addposition"
	"github.com/aquamarine66/tripgo-course/internal/usecase/trip/create"
	"github.com/aquamarine66/tripgo-course/internal/usecase/trip/finish"
	"github.com/aquamarine66/tripgo-course/internal/usecase/trip/get"
	"github.com/aquamarine66/tripgo-course/internal/usecase/trip/listpositions"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m,
		goleak.IgnoreTopFunction("google.golang.org/grpc/internal/grpcsync.(*CallbackSerializer).run"),
	)
}

type noopTxManager struct{}

func (noopTxManager) Do(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}

type memRepo struct {
	mu          sync.Mutex
	trips       map[uuid.UUID]model.Trip
	positions   map[uuid.UUID][]model.TripPosition
	nextPosID   int64
	errOnSave   error
	panicOnGet  bool
	seenTraceID trace.TraceID
}

func newMemRepo() *memRepo {
	return &memRepo{
		trips:     make(map[uuid.UUID]model.Trip),
		positions: make(map[uuid.UUID][]model.TripPosition),
	}
}

func (r *memRepo) Save(ctx context.Context, t *model.Trip) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if sc := trace.SpanContextFromContext(ctx); sc.HasTraceID() {
		r.seenTraceID = sc.TraceID()
	}
	if r.errOnSave != nil {
		return r.errOnSave
	}
	for _, existing := range r.trips {
		if existing.DriverID == t.DriverID && existing.Status == string(domaintrip.StatusActive) {
			return domaintrip.ErrDriverBusy
		}
	}
	r.trips[t.ID] = *t
	return nil
}

func (r *memRepo) AddStatusHistory(context.Context, model.StatusChange) error {
	return nil
}

func (r *memRepo) GetByID(_ context.Context, id uuid.UUID) (*model.Trip, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.panicOnGet {
		panic("boom")
	}
	t, ok := r.trips[id]
	if !ok {
		return nil, domaintrip.ErrTripNotFound
	}
	cp := t
	return &cp, nil
}

func (r *memRepo) GetByIDForUpdate(ctx context.Context, id uuid.UUID) (*model.Trip, error) {
	return r.GetByID(ctx, id)
}

func (r *memRepo) Update(_ context.Context, t *model.Trip) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.trips[t.ID]; !ok {
		return domaintrip.ErrTripNotFound
	}
	r.trips[t.ID] = *t
	return nil
}

func (r *memRepo) SavePosition(_ context.Context, pos *model.TripPosition) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextPosID++
	pos.ID = r.nextPosID
	r.positions[pos.TripID] = append(r.positions[pos.TripID], *pos)
	return nil
}

func (r *memRepo) UpdateLastPositionAt(_ context.Context, tripID uuid.UUID, at time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	t, ok := r.trips[tripID]
	if !ok {
		return domaintrip.ErrTripNotFound
	}
	cpAt := at
	t.LastPositionAt = &cpAt
	r.trips[tripID] = t
	return nil
}

func (r *memRepo) ListPositions(_ context.Context, tripID uuid.UUID) ([]model.TripPosition, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	src := r.positions[tripID]
	out := make([]model.TripPosition, len(src))
	copy(out, src)
	return out, nil
}

type fakeMetrics struct {
	mu      sync.Mutex
	methods []string
	codes   []string
}

func (m *fakeMetrics) ObserveRPCServerDuration(_ context.Context, _ float64, method, statusCode string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.methods = append(m.methods, method)
	m.codes = append(m.codes, statusCode)
}

func startTestServer(t *testing.T, hubBuffer int) (
	tripv1.TripServiceClient,
	healthpb.HealthClient,
	reflectionpb.ServerReflectionClient,
	*memRepo,
	*fakeMetrics,
) {
	t.Helper()

	repo := newMemRepo()
	txMgr := noopTxManager{}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	metrics := &fakeMetrics{}
	hub := positions.NewHub(hubBuffer)
	tp := sdktrace.NewTracerProvider()
	t.Cleanup(func() {
		_ = tp.Shutdown(context.Background())
	})

	createUC := create.New(repo, txMgr, nil, logger)
	getUC := get.New(repo)
	finishUC := finish.New(repo, txMgr, nil, logger, finish.WithStreamCloser(hub))
	addPosUC := addposition.New(repo, txMgr, nil, nil, addposition.WithBroadcaster(hub))
	listPosUC := listpositions.New(repo)

	srv, healthSrv := New(Config{
		TracerProvider:        tp,
		Propagator:            propagation.TraceContext{},
		Metrics:               metrics,
		Logger:                logger,
		CreateHandler:         grpccreate.New(createUC, logger),
		GetHandler:            grpcget.New(getUC, logger),
		FinishHandler:         grpcfinish.New(finishUC, logger),
		AddPositionHandler:    grpcaddpos.New(addPosUC, logger),
		ListPositionsHandler:  grpclistpos.New(listPosUC, logger),
		WatchPositionsHandler: grpcwatch.New(getUC, hub, logger),
	})

	lis := bufconn.Listen(1024 * 1024)
	go func() {
		_ = srv.Serve(lis)
	}()

	conn, err := grpc.NewClient(
		"passthrough:///bufconn",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			return lis.Dial()
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	require.NoError(t, err)

	t.Cleanup(func() {
		_ = conn.Close()
		hub.Close()
		healthSrv.Shutdown()
		srv.GracefulStop()
		_ = lis.Close()
	})

	return tripv1.NewTripServiceClient(conn),
		healthpb.NewHealthClient(conn),
		reflectionpb.NewServerReflectionClient(conn),
		repo,
		metrics
}

func TestTripService_UnaryAndErrorMapping(t *testing.T) {
	client, healthClient, reflClient, repo, metrics := startTestServer(t, 8)
	ctx := context.Background()

	// health check и reflection включены
	hResp, err := healthClient.Check(ctx, &healthpb.HealthCheckRequest{Service: tripv1.TripService_ServiceDesc.ServiceName})
	require.NoError(t, err)
	require.Equal(t, healthpb.HealthCheckResponse_SERVING, hResp.GetStatus())

	rStream, err := reflClient.ServerReflectionInfo(ctx)
	require.NoError(t, err)
	require.NoError(t, rStream.Send(&reflectionpb.ServerReflectionRequest{
		MessageRequest: &reflectionpb.ServerReflectionRequest_ListServices{ListServices: "*"},
	}))
	reflResp, err := rStream.Recv()
	require.NoError(t, err)
	require.NotEmpty(t, reflResp.GetListServicesResponse().GetService())
	require.NoError(t, rStream.CloseSend())

	userID := uuid.NewString()
	driverID := uuid.NewString()

	// проверяем успешный CreateTrip
	created, err := client.CreateTrip(ctx, &tripv1.CreateTripRequest{
		UserId:     userID,
		DriverId:   driverID,
		StartPoint: &tripv1.Coordinates{Latitude: 55.75, Longitude: 37.61},
		EndPoint:   &tripv1.Coordinates{Latitude: 55.76, Longitude: 37.62},
		Price:      500,
	})
	require.NoError(t, err)
	require.Equal(t, tripv1.TripStatus_TRIP_STATUS_ACTIVE, created.GetStatus())

	// конфликт активного водителя мапится в ALREADY_EXISTS
	_, err = client.CreateTrip(ctx, &tripv1.CreateTripRequest{
		UserId:     uuid.NewString(),
		DriverId:   driverID,
		StartPoint: &tripv1.Coordinates{Latitude: 55.75, Longitude: 37.61},
		EndPoint:   &tripv1.Coordinates{Latitude: 55.76, Longitude: 37.62},
		Price:      500,
	})
	require.Equal(t, codes.AlreadyExists, status.Code(err))

	// валидация -> INVALID_ARGUMENT
	_, err = client.CreateTrip(ctx, &tripv1.CreateTripRequest{UserId: "bad"})
	require.Equal(t, codes.InvalidArgument, status.Code(err))

	// чтение существующей поездки и NOT_FOUND
	got, err := client.GetTrip(ctx, &tripv1.GetTripRequest{TripId: created.GetId()})
	require.NoError(t, err)
	require.Equal(t, created.GetId(), got.GetId())

	_, err = client.GetTrip(ctx, &tripv1.GetTripRequest{TripId: uuid.NewString()})
	require.Equal(t, codes.NotFound, status.Code(err))

	// добавление координат и фильтрация ListPositions (from/to/limit и ошибки)
	t0 := time.Now().UTC().Add(-2 * time.Minute)
	t1 := t0.Add(time.Minute)
	t2 := t1.Add(30 * time.Second)

	for _, rec := range []time.Time{t0, t1, t2} {
		_, err = client.AddPosition(ctx, &tripv1.AddPositionRequest{
			TripId:      created.GetId(),
			Coordinates: &tripv1.Coordinates{Latitude: 55.75, Longitude: 37.61},
			RecordedAt:  timestamppb.New(rec),
		})
		require.NoError(t, err)
	}

	listed, err := client.ListPositions(ctx, &tripv1.ListPositionsRequest{
		TripId: created.GetId(),
		From:   timestamppb.New(t1),
		Limit:  1,
	})
	require.NoError(t, err)
	require.Len(t, listed.GetPositions(), 1)
	require.Equal(t, t1.Unix(), listed.GetPositions()[0].GetRecordedAt().AsTime().Unix())

	_, err = client.ListPositions(ctx, &tripv1.ListPositionsRequest{
		TripId: created.GetId(),
		Limit:  -1,
	})
	require.Equal(t, codes.InvalidArgument, status.Code(err))

	_, err = client.ListPositions(ctx, &tripv1.ListPositionsRequest{
		TripId: created.GetId(),
		From:   timestamppb.New(t2),
		To:     timestamppb.New(t0),
	})
	require.Equal(t, codes.InvalidArgument, status.Code(err))

	// успешное завершение поездки, а повторные операции с ней отдают FAILED_PRECONDITION
	finished, err := client.FinishTrip(ctx, &tripv1.FinishTripRequest{TripId: created.GetId()})
	require.NoError(t, err)
	require.Equal(t, tripv1.TripStatus_TRIP_STATUS_COMPLETED, finished.GetStatus())

	_, err = client.FinishTrip(ctx, &tripv1.FinishTripRequest{TripId: created.GetId()})
	require.Equal(t, codes.FailedPrecondition, status.Code(err))

	_, err = client.AddPosition(ctx, &tripv1.AddPositionRequest{
		TripId:      created.GetId(),
		Coordinates: &tripv1.Coordinates{Latitude: 55.75, Longitude: 37.61},
		RecordedAt:  timestamppb.New(time.Now().UTC()),
	})
	require.Equal(t, codes.FailedPrecondition, status.Code(err))

	// внутренняя ошибка репозитория -> INTERNAL без утечки деталей
	repo.errOnSave = errors.New("secret sql error")
	_, err = client.CreateTrip(ctx, &tripv1.CreateTripRequest{
		UserId:     uuid.NewString(),
		DriverId:   uuid.NewString(),
		StartPoint: &tripv1.Coordinates{Latitude: 55.75, Longitude: 37.61},
		EndPoint:   &tripv1.Coordinates{Latitude: 55.76, Longitude: 37.62},
		Price:      100,
	})
	require.Equal(t, codes.Internal, status.Code(err))
	require.NotContains(t, err.Error(), "secret sql error")
	repo.errOnSave = nil

	// паника перехватывается recover interceptor-ом и превращается в INTERNAL
	repo.panicOnGet = true
	_, err = client.GetTrip(ctx, &tripv1.GetTripRequest{TripId: created.GetId()})
	require.Equal(t, codes.Internal, status.Code(err))
	repo.panicOnGet = false

	// метрики сервера записаны
	metrics.mu.Lock()
	require.NotEmpty(t, metrics.methods)
	metrics.mu.Unlock()
}

func TestTripService_TracePropagation(t *testing.T) {
	client, _, _, repo, _ := startTestServer(t, 4)

	traceID, err := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	require.NoError(t, err)
	traceparent := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	ctx := metadata.NewOutgoingContext(context.Background(), metadata.Pairs("traceparent", traceparent))

	_, err = client.CreateTrip(ctx, &tripv1.CreateTripRequest{
		UserId:     uuid.NewString(),
		DriverId:   uuid.NewString(),
		StartPoint: &tripv1.Coordinates{Latitude: 55.75, Longitude: 37.61},
		EndPoint:   &tripv1.Coordinates{Latitude: 55.76, Longitude: 37.62},
		Price:      350,
	})
	require.NoError(t, err)

	repo.mu.Lock()
	require.Equal(t, traceID, repo.seenTraceID)
	repo.mu.Unlock()
}

func TestTripService_WatchTripPositions(t *testing.T) {
	client, _, _, _, _ := startTestServer(t, 2)
	ctx := context.Background()

	// несуществующая поездка -> NOT_FOUND
	streamMissing, err := client.WatchTripPositions(ctx, &tripv1.WatchTripPositionsRequest{TripId: uuid.NewString()})
	require.NoError(t, err)
	_, err = streamMissing.Recv()
	require.Equal(t, codes.NotFound, status.Code(err))

	created, err := client.CreateTrip(ctx, &tripv1.CreateTripRequest{
		UserId:     uuid.NewString(),
		DriverId:   uuid.NewString(),
		StartPoint: &tripv1.Coordinates{Latitude: 55.75, Longitude: 37.61},
		EndPoint:   &tripv1.Coordinates{Latitude: 55.76, Longitude: 37.62},
		Price:      450,
	})
	require.NoError(t, err)

	watchCtx, cancelWatch := context.WithCancel(ctx)
	defer cancelWatch()

	stream, err := client.WatchTripPositions(watchCtx, &tripv1.WatchTripPositionsRequest{TripId: created.GetId()})
	require.NoError(t, err)

	// ждём подтверждения подписки на сервере по начальным заголовкам стрима без sleep
	_, err = stream.Header()
	require.NoError(t, err)

	now := time.Now().UTC()
	_, err = client.AddPosition(ctx, &tripv1.AddPositionRequest{
		TripId:      created.GetId(),
		Coordinates: &tripv1.Coordinates{Latitude: 55.751, Longitude: 37.612},
		RecordedAt:  timestamppb.New(now),
	})
	require.NoError(t, err)

	pos, err := stream.Recv()
	require.NoError(t, err)
	require.Equal(t, created.GetId(), pos.GetTripId())
	require.InDelta(t, 55.751, pos.GetCoordinates().GetLatitude(), 1e-9)

	// при завершении поездки стрим закрывается штатно с io.EOF
	_, err = client.FinishTrip(ctx, &tripv1.FinishTripRequest{TripId: created.GetId()})
	require.NoError(t, err)

	_, err = stream.Recv()
	require.ErrorIs(t, err, io.EOF)

	// подписка на уже завершённую поездку сразу даёт FAILED_PRECONDITION
	streamCompleted, err := client.WatchTripPositions(ctx, &tripv1.WatchTripPositionsRequest{TripId: created.GetId()})
	require.NoError(t, err)
	_, err = streamCompleted.Recv()
	require.Equal(t, codes.FailedPrecondition, status.Code(err))
}

func TestTripService_WatchTripPositions_MultipleAndCancel(t *testing.T) {
	client, _, _, _, _ := startTestServer(t, 4)
	ctx := context.Background()

	created, err := client.CreateTrip(ctx, &tripv1.CreateTripRequest{
		UserId:     uuid.NewString(),
		DriverId:   uuid.NewString(),
		StartPoint: &tripv1.Coordinates{Latitude: 55.75, Longitude: 37.61},
		EndPoint:   &tripv1.Coordinates{Latitude: 55.76, Longitude: 37.62},
		Price:      500,
	})
	require.NoError(t, err)

	ctx1, cancel1 := context.WithCancel(ctx)
	defer cancel1()
	stream1, err := client.WatchTripPositions(ctx1, &tripv1.WatchTripPositionsRequest{TripId: created.GetId()})
	require.NoError(t, err)
	_, err = stream1.Header()
	require.NoError(t, err)

	ctx2, cancel2 := context.WithCancel(ctx)
	defer cancel2()
	stream2, err := client.WatchTripPositions(ctx2, &tripv1.WatchTripPositionsRequest{TripId: created.GetId()})
	require.NoError(t, err)
	_, err = stream2.Header()
	require.NoError(t, err)

	cancelCtx, cancelDrop := context.WithCancel(ctx)
	dropStream, err := client.WatchTripPositions(cancelCtx, &tripv1.WatchTripPositionsRequest{TripId: created.GetId()})
	require.NoError(t, err)
	_, err = dropStream.Header()
	require.NoError(t, err)

	// третий клиент отключается сам и не мешает двум другим подписчикам
	cancelDrop()
	_, err = dropStream.Recv()
	require.Error(t, err)

	t0 := time.Now().UTC()
	_, err = client.AddPosition(ctx, &tripv1.AddPositionRequest{
		TripId:      created.GetId(),
		Coordinates: &tripv1.Coordinates{Latitude: 55.755, Longitude: 37.615},
		RecordedAt:  timestamppb.New(t0),
	})
	require.NoError(t, err)

	pos1, err := stream1.Recv()
	require.NoError(t, err)
	require.InDelta(t, 55.755, pos1.GetCoordinates().GetLatitude(), 1e-9)

	pos2, err := stream2.Recv()
	require.NoError(t, err)
	require.InDelta(t, 55.755, pos2.GetCoordinates().GetLatitude(), 1e-9)

	// завершаем поездку — оба оставшихся стрима закрываются с io.EOF
	_, err = client.FinishTrip(ctx, &tripv1.FinishTripRequest{TripId: created.GetId()})
	require.NoError(t, err)

	_, err = stream1.Recv()
	require.ErrorIs(t, err, io.EOF)
	_, err = stream2.Recv()
	require.ErrorIs(t, err, io.EOF)
}
