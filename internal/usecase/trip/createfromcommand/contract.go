//go:generate go tool mockgen -source ${GOFILE} -destination mocks_test.go -package ${GOPACKAGE}_test
package createfromcommand

import (
	"context"

	"github.com/google/uuid"

	"github.com/aquamarine66/tripgo-course/internal/model"
)

type (
	commandRepository interface {
		IsCommandProcessed(ctx context.Context, commandID uuid.UUID) (bool, error)
		SaveProcessedCommand(ctx context.Context, commandID, tripID uuid.UUID) (bool, error)
	}

	tripCreator interface {
		Execute(ctx context.Context, in model.CreateTripInput) (*model.Trip, error)
	}

	txManager interface {
		Do(ctx context.Context, fn func(ctx context.Context) error) error
	}
)
