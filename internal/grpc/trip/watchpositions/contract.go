package watchpositions

import (
	"context"

	"github.com/google/uuid"

	"github.com/aquamarine66/tripgo-course/internal/model"
)

type tripGetter interface {
	Execute(ctx context.Context, id uuid.UUID) (*model.Trip, error)
}

type positionHub interface {
	Subscribe(tripID uuid.UUID) (<-chan model.TripPosition, func(), bool)
}
