package positions_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/goleak"

	"github.com/aquamarine66/tripgo-course/internal/model"
	"github.com/aquamarine66/tripgo-course/internal/stream/positions"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func TestHub_MultipleSubscribersReceivePositions(t *testing.T) {
	t.Parallel()

	hub := positions.NewHub(4)
	defer hub.Close()

	tripID := uuid.New()
	ch1, unsub1, ok1 := hub.Subscribe(tripID)
	ch2, unsub2, ok2 := hub.Subscribe(tripID)
	if !ok1 || !ok2 {
		t.Fatal("expected both subscriptions to succeed")
	}
	defer unsub1()
	defer unsub2()

	pos := model.TripPosition{
		ID:         10,
		TripID:     tripID,
		Latitude:   59.93,
		Longitude:  30.33,
		RecordedAt: time.Now().UTC(),
	}
	hub.Publish(pos)

	for i, ch := range []<-chan model.TripPosition{ch1, ch2} {
		select {
		case got, open := <-ch:
			if !open || got.ID != pos.ID {
				t.Fatalf("subscriber %d got (%+v, open=%v), want ID=%d", i+1, got, open, pos.ID)
			}
		case <-time.After(time.Second):
			t.Fatalf("subscriber %d timed out", i+1)
		}
	}
}

func TestHub_SlowSubscriberDroppedWithoutBlockingOthers(t *testing.T) {
	t.Parallel()

	hub := positions.NewHub(2)
	defer hub.Close()

	tripID := uuid.New()
	slowCh, unsubSlow, _ := hub.Subscribe(tripID)
	fastCh, unsubFast, _ := hub.Subscribe(tripID)
	defer unsubSlow()
	defer unsubFast()

	// заполняем буфер (ёмкость 2), fast читает, slow не читает
	for id := int64(1); id <= 3; id++ {
		hub.Publish(model.TripPosition{ID: id, TripID: tripID})
		got := <-fastCh
		if got.ID != id {
			t.Fatalf("fast subscriber got ID=%d, want %d", got.ID, id)
		}
	}

	// на 3-м сообщении канал медленного подписчика должен быть закрыт
	_, open := <-slowCh
	if open {
		_, open = <-slowCh
	}
	if open {
		_, open = <-slowCh
	}
	if open {
		t.Fatal("expected slow subscriber channel to be closed on overflow")
	}
}

func TestHub_CloseTripClosesSubscriberChannels(t *testing.T) {
	t.Parallel()

	hub := positions.NewHub(2)
	defer hub.Close()

	tripID := uuid.New()
	ch, unsub, ok := hub.Subscribe(tripID)
	if !ok {
		t.Fatal("expected subscription to succeed")
	}
	defer unsub()

	hub.CloseTrip(tripID)

	select {
	case _, open := <-ch:
		if open {
			t.Fatal("expected channel to be closed after CloseTrip")
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for subscriber channel to close")
	}
}
