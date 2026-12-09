package positions

import (
	"sync"

	"github.com/google/uuid"

	"github.com/aquamarine66/tripgo-course/internal/model"
)

const defaultBufferSize = 16

type subscriber struct {
	ch     chan model.TripPosition
	closed bool
}

// хаб в памяти для рассылки новых координат поездки активным grpc-подписчикам
type Hub struct {
	bufferSize int
	mu         sync.Mutex
	closed     bool
	subs       map[uuid.UUID]map[*subscriber]struct{}
}

// создаём хаб с заданным размером буфера на одного подписчика
func NewHub(bufferSize int) *Hub {
	if bufferSize <= 0 {
		bufferSize = defaultBufferSize
	}
	return &Hub{
		bufferSize: bufferSize,
		subs:       make(map[uuid.UUID]map[*subscriber]struct{}),
	}
}

// подписываем клиента на координаты поездки; возвращаем канал точек, функцию отписки
// и false, если сервис уже в процессе остановки
func (h *Hub) Subscribe(tripID uuid.UUID) (<-chan model.TripPosition, func(), bool) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.closed {
		return nil, func() {}, false
	}

	sub := &subscriber{
		ch: make(chan model.TripPosition, h.bufferSize),
	}
	set := h.subs[tripID]
	if set == nil {
		set = make(map[*subscriber]struct{})
		h.subs[tripID] = set
	}
	set[sub] = struct{}{}

	return sub.ch, func() { h.remove(tripID, sub) }, true
}

// рассылаем точку всем текущим подписчикам; медленных с переполненным буфером отключаем
func (h *Hub) Publish(pos model.TripPosition) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.closed {
		return
	}

	set := h.subs[pos.TripID]
	for sub := range set {
		select {
		case sub.ch <- pos:
		default:
			delete(set, sub)
			if !sub.closed {
				sub.closed = true
				close(sub.ch)
			}
		}
	}
	if len(set) == 0 {
		delete(h.subs, pos.TripID)
	}
}

// закрываем все потоки по поездке сразу после её завершения
func (h *Hub) CloseTrip(tripID uuid.UUID) {
	h.mu.Lock()
	defer h.mu.Unlock()

	set := h.subs[tripID]
	for sub := range set {
		if !sub.closed {
			sub.closed = true
			close(sub.ch)
		}
	}
	delete(h.subs, tripID)
}

// закрываем все активные подписки при остановке сервиса
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.closed = true
	for tripID, set := range h.subs {
		for sub := range set {
			if !sub.closed {
				sub.closed = true
				close(sub.ch)
			}
		}
		delete(h.subs, tripID)
	}
}

func (h *Hub) remove(tripID uuid.UUID, sub *subscriber) {
	h.mu.Lock()
	defer h.mu.Unlock()

	set := h.subs[tripID]
	if set != nil {
		delete(set, sub)
		if len(set) == 0 {
			delete(h.subs, tripID)
		}
	}
	if !sub.closed {
		sub.closed = true
		close(sub.ch)
	}
}
