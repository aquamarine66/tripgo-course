package finish

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	domaintrip "github.com/aquamarine66/tripgo-course/internal/domain/trip"
	"github.com/aquamarine66/tripgo-course/internal/model"
)

const eventTypeTripCompleted = "trip.completed"

// дополнительная опция настройки юзкейса завершения поездки
type Option func(*UseCase)

// подключаем публикатор события о завершении поездки в брокер
func WithEventPublisher(p eventPublisher) Option {
	return func(u *UseCase) {
		u.publisher = p
	}
}

// подключаем закрытие активных стримов WatchTripPositions при завершении поездки
func WithStreamCloser(c streamCloser) Option {
	return func(u *UseCase) {
		u.streamCloser = c
	}
}

// завершает активную поездку, пишет переход в журнал и публикует событие
type UseCase struct {
	repo         tripRepository
	txManager    txManager
	metrics      tripMetrics
	logger       *slog.Logger
	publisher    eventPublisher
	streamCloser streamCloser
	now          func() time.Time
	newEventID   func() uuid.UUID
}

// собираем юзкейс завершения поездки
func New(
	repo tripRepository,
	txManager txManager,
	metrics tripMetrics,
	logger *slog.Logger,
	opts ...Option,
) *UseCase {
	uc := &UseCase{
		repo:      repo,
		txManager: txManager,
		metrics:   metrics,
		logger:    logger,
		now: func() time.Time {
			return time.Now().UTC().Truncate(time.Microsecond)
		},
		newEventID: uuid.New,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(uc)
		}
	}
	return uc
}

// читаем поездку с блокировкой строки в транзакции, меняем статус и сохраняем с историей
func (u *UseCase) Execute(ctx context.Context, id uuid.UUID) (*model.Trip, error) {
	if id == uuid.Nil {
		return nil, domaintrip.NewValidationError("tripId", "tripId must be a non-empty UUID")
	}

	finishedAt := u.now()

	var result model.Trip
	err := u.txManager.Do(ctx, func(txCtx context.Context) error {
		stored, err := u.repo.GetByIDForUpdate(txCtx, id)
		if err != nil {
			return err
		}

		fromStatus := stored.Status
		entity := stored.ToDomain()
		if err := entity.Finish(finishedAt); err != nil {
			return err
		}

		result = model.TripFromDomain(entity)
		if err := u.repo.Update(txCtx, &result); err != nil {
			return err
		}

		return u.repo.AddStatusHistory(txCtx, model.StatusChange{
			TripID:     id,
			FromStatus: &fromStatus,
			ToStatus:   result.Status,
			Reason:     "trip finished",
			ChangedAt:  finishedAt,
		})
	})
	if err != nil {
		return nil, fmt.Errorf("finish trip: %w", err)
	}

	if u.streamCloser != nil {
		u.streamCloser.CloseTrip(result.ID)
	}

	if u.publisher != nil {
		event := model.TripCompletedEvent{
			EventID:    u.newEventID(),
			EventType:  eventTypeTripCompleted,
			TripID:     result.ID,
			UserID:     result.UserID,
			DriverID:   result.DriverID,
			Price:      result.Price,
			StartedAt:  result.StartedAt.UTC(),
			FinishedAt: finishedAt,
			OccurredAt: u.now(),
		}
		if pubErr := u.publisher.PublishTripCompleted(ctx, event); pubErr != nil && u.logger != nil {
			// поездку в базе не откатываем — клиент должен получить успешный ответ
			u.logger.ErrorContext(ctx, "failed to publish trip completed event",
				"trip_id", result.ID.String(),
				"event_id", event.EventID.String(),
				"error", pubErr,
			)
		}
	}

	if u.metrics != nil {
		u.metrics.IncTripCompleted(ctx)
	}
	if u.logger != nil {
		u.logger.InfoContext(ctx, "trip completed",
			"trip_id", result.ID.String(),
			"driver_id", result.DriverID.String(),
		)
	}

	return &result, nil
}
