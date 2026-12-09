package createfromcommand

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	domaintrip "github.com/aquamarine66/tripgo-course/internal/domain/trip"
	"github.com/aquamarine66/tripgo-course/internal/model"
)

var errCommandDuplicate = errors.New("command already processed")

// результат выполнения команды из брокера
type Result struct {
	Trip      *model.Trip
	Duplicate bool
}

// идемпотентно создаёт поездку по команде из kafka в одной транзакции с таблицей processed_commands
type UseCase struct {
	repo      commandRepository
	creator   tripCreator
	txManager txManager
}

// собираем юзкейс обработки входящей команды создания поездки
func New(repo commandRepository, creator tripCreator, txManager txManager) *UseCase {
	return &UseCase{
		repo:      repo,
		creator:   creator,
		txManager: txManager,
	}
}

// проверяем валидность команды и выполняем идемпотентное создание поездки
func (u *UseCase) Execute(ctx context.Context, cmd model.CreateTripCommand) (Result, error) {
	if cmd.CommandID == uuid.Nil {
		return Result{}, domaintrip.NewValidationError("command_id", "command_id must be a non-empty UUID")
	}
	if cmd.IssuedAt.IsZero() {
		return Result{}, domaintrip.NewValidationError("issued_at", "issued_at is required")
	}

	var res Result
	err := u.txManager.Do(ctx, func(txCtx context.Context) error {
		processed, err := u.repo.IsCommandProcessed(txCtx, cmd.CommandID)
		if err != nil {
			return err
		}
		if processed {
			res.Duplicate = true
			return nil
		}

		trip, err := u.creator.Execute(txCtx, model.CreateTripInput{
			UserID:   cmd.UserID,
			DriverID: cmd.DriverID,
			Price:    cmd.Price,
			StartLat: cmd.StartLat,
			StartLng: cmd.StartLng,
			EndLat:   cmd.EndLat,
			EndLng:   cmd.EndLng,
		})
		if err != nil {
			return err
		}

		inserted, err := u.repo.SaveProcessedCommand(txCtx, cmd.CommandID, trip.ID)
		if err != nil {
			return err
		}
		if !inserted {
			// параллельная доставка успела зафиксировать тот же command_id — откатываем вторую поездку
			return errCommandDuplicate
		}

		res.Trip = trip
		return nil
	})
	if err != nil {
		if errors.Is(err, errCommandDuplicate) {
			return Result{Duplicate: true}, nil
		}
		return Result{}, fmt.Errorf("create trip from command: %w", err)
	}

	return res, nil
}
