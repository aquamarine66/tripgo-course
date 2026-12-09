package listpositions

import (
	"context"

	"github.com/google/uuid"

	"github.com/aquamarine66/tripgo-course/internal/model"
)

type useCase interface {
	Execute(ctx context.Context, tripID uuid.UUID) ([]model.TripPosition, error)
}
