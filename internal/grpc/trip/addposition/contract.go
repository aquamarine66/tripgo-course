package addposition

import (
	"context"

	"github.com/aquamarine66/tripgo-course/internal/model"
)

type useCase interface {
	Execute(ctx context.Context, in model.CreatePositionInput) (*model.TripPosition, error)
}
