package watchpositions_test

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	domaintrip "github.com/aquamarine66/tripgo-course/internal/domain/trip"
	tripv1 "github.com/aquamarine66/tripgo-course/internal/generated/trip/v1"
	"github.com/aquamarine66/tripgo-course/internal/grpc/trip/watchpositions"
	"github.com/aquamarine66/tripgo-course/internal/model"
	"github.com/aquamarine66/tripgo-course/internal/stream/positions"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

type activeTripGetter struct {
	trip *model.Trip
}

func (g *activeTripGetter) Execute(context.Context, uuid.UUID) (*model.Trip, error) {
	return g.trip, nil
}

type fakeStream struct {
	grpc.ServerStreamingServer[tripv1.Position]
	ctx          context.Context
	headerSent   chan struct{}
	firstSendHit chan struct{}
	blockSend    chan struct{}
	sentIDs      chan int64
	mu           sync.Mutex
	sent         []*tripv1.Position
}

func newFakeStream(ctx context.Context, blockFirstSend bool) *fakeStream {
	s := &fakeStream{
		ctx:          ctx,
		headerSent:   make(chan struct{}),
		firstSendHit: make(chan struct{}),
		sentIDs:      make(chan int64, 8),
	}
	if blockFirstSend {
		s.blockSend = make(chan struct{})
	}
	return s
}

func (s *fakeStream) Context() context.Context { return s.ctx }
func (s *fakeStream) SendHeader(metadata.MD) error {
	close(s.headerSent)
	return nil
}

func (s *fakeStream) Send(pos *tripv1.Position) error {
	s.mu.Lock()
	isFirst := len(s.sent) == 0
	s.sent = append(s.sent, pos)
	s.mu.Unlock()

	if isFirst {
		close(s.firstSendHit)
		if s.blockSend != nil {
			<-s.blockSend
		}
	}
	s.sentIDs <- pos.GetId()
	return nil
}

func TestHandler_SlowClientDroppedWhileFastReceivesAll(t *testing.T) {
	tripID := uuid.New()
	hub := positions.NewHub(1)
	defer hub.Close()

	getter := &activeTripGetter{
		trip: &model.Trip{
			ID:     tripID,
			Status: string(domaintrip.StatusActive),
		},
	}
	h := watchpositions.New(getter, hub, slog.New(slog.NewTextHandler(io.Discard, nil)))

	slowStream := newFakeStream(context.Background(), true)
	fastStream := newFakeStream(context.Background(), false)

	slowDone := make(chan error, 1)
	go func() {
		slowDone <- h.Handle(&tripv1.WatchTripPositionsRequest{TripId: tripID.String()}, slowStream)
	}()

	fastDone := make(chan error, 1)
	go func() {
		fastDone <- h.Handle(&tripv1.WatchTripPositionsRequest{TripId: tripID.String()}, fastStream)
	}()

	<-slowStream.headerSent
	<-fastStream.headerSent

	// первая точка блокирует медленного клиента внутри Send, а быстрый сразу её забирает
	hub.Publish(model.TripPosition{ID: 1, TripID: tripID, Latitude: 55.75, Longitude: 37.61, RecordedAt: time.Now().UTC()})
	<-slowStream.firstSendHit
	require.Equal(t, int64(1), <-fastStream.sentIDs)

	// вторая заполняет буфер медленного (cap=1), быстрый её забирает
	hub.Publish(model.TripPosition{ID: 2, TripID: tripID, Latitude: 55.76, Longitude: 37.62, RecordedAt: time.Now().UTC()})
	require.Equal(t, int64(2), <-fastStream.sentIDs)

	// третья переполняет буфер медленного и отключает его в Hub; быстрый её получает
	hub.Publish(model.TripPosition{ID: 3, TripID: tripID, Latitude: 55.77, Longitude: 37.63, RecordedAt: time.Now().UTC()})
	require.Equal(t, int64(3), <-fastStream.sentIDs)

	// разблокируем Send у медленного — хендлер дочитывает буфер и штатно закрывается
	close(slowStream.blockSend)
	require.NoError(t, <-slowDone)

	// быстрый подписчик по-прежнему жив и получает четвёртую точку до CloseTrip
	hub.Publish(model.TripPosition{ID: 4, TripID: tripID, Latitude: 55.78, Longitude: 37.64, RecordedAt: time.Now().UTC()})
	require.Equal(t, int64(4), <-fastStream.sentIDs)

	hub.CloseTrip(tripID)
	require.NoError(t, <-fastDone)
}
