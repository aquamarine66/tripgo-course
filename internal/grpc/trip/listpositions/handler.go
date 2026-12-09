package listpositions

import (
	"context"
	"log/slog"
	"time"

	domaintrip "github.com/aquamarine66/tripgo-course/internal/domain/trip"
	tripv1 "github.com/aquamarine66/tripgo-course/internal/generated/trip/v1"
	"github.com/aquamarine66/tripgo-course/internal/grpc/domainerror"
	"github.com/aquamarine66/tripgo-course/internal/grpc/trip/convert"
)

// обрабатывает grpc-вызов ListPositions через общий юзкейс чтения маршрута
type Handler struct {
	useCase useCase
	logger  *slog.Logger
}

// собираем grpc-хендлер списка координат
func New(uc useCase, logger *slog.Logger) *Handler {
	return &Handler{
		useCase: uc,
		logger:  logger,
	}
}

// возвращаем координаты поездки с поддержкой фильтров from/to и limit
func (h *Handler) Handle(ctx context.Context, req *tripv1.ListPositionsRequest) (*tripv1.ListPositionsResponse, error) {
	if req == nil {
		err := domaintrip.NewValidationError("", "request is required")
		return nil, domainerror.Status(ctx, h.logger, tripv1.TripService_ListPositions_FullMethodName, err)
	}

	tripID, err := convert.ParseUUID("trip_id", req.GetTripId())
	if err != nil {
		return nil, domainerror.Status(ctx, h.logger, tripv1.TripService_ListPositions_FullMethodName, err)
	}

	limit := req.GetLimit()
	if limit < 0 {
		err := domaintrip.NewValidationError("limit", "limit must be non-negative")
		return nil, domainerror.Status(ctx, h.logger, tripv1.TripService_ListPositions_FullMethodName, err)
	}

	var from, to time.Time
	hasFrom := req.GetFrom() != nil
	hasTo := req.GetTo() != nil
	if hasFrom {
		from, err = convert.TimeFromTimestamp("from", req.GetFrom())
		if err != nil {
			return nil, domainerror.Status(ctx, h.logger, tripv1.TripService_ListPositions_FullMethodName, err)
		}
	}
	if hasTo {
		to, err = convert.TimeFromTimestamp("to", req.GetTo())
		if err != nil {
			return nil, domainerror.Status(ctx, h.logger, tripv1.TripService_ListPositions_FullMethodName, err)
		}
	}
	if hasFrom && hasTo && from.After(to) {
		err := domaintrip.NewValidationError("from", "from must not be after to")
		return nil, domainerror.Status(ctx, h.logger, tripv1.TripService_ListPositions_FullMethodName, err)
	}

	positions, err := h.useCase.Execute(ctx, tripID)
	if err != nil {
		return nil, domainerror.Status(ctx, h.logger, tripv1.TripService_ListPositions_FullMethodName, err)
	}

	out := make([]*tripv1.Position, 0, len(positions))
	for _, pos := range positions {
		if hasFrom && pos.RecordedAt.Before(from) {
			continue
		}
		if hasTo && pos.RecordedAt.After(to) {
			continue
		}
		out = append(out, convert.PositionToProto(pos))
		if limit > 0 && len(out) >= int(limit) {
			break
		}
	}

	return &tripv1.ListPositionsResponse{Positions: out}, nil
}
