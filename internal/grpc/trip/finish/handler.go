package finish

import (
	"context"
	"log/slog"

	domaintrip "github.com/aquamarine66/tripgo-course/internal/domain/trip"
	tripv1 "github.com/aquamarine66/tripgo-course/internal/generated/trip/v1"
	"github.com/aquamarine66/tripgo-course/internal/grpc/domainerror"
	"github.com/aquamarine66/tripgo-course/internal/grpc/trip/convert"
)

// обрабатывает grpc-вызов FinishTrip через общий юзкейс завершения поездки
type Handler struct {
	useCase useCase
	logger  *slog.Logger
}

// собираем grpc-хендлер завершения поездки
func New(uc useCase, logger *slog.Logger) *Handler {
	return &Handler{
		useCase: uc,
		logger:  logger,
	}
}

// завершаем активную поездку и возвращаем обновлённое состояние
func (h *Handler) Handle(ctx context.Context, req *tripv1.FinishTripRequest) (*tripv1.Trip, error) {
	if req == nil {
		err := domaintrip.NewValidationError("", "request is required")
		return nil, domainerror.Status(ctx, h.logger, tripv1.TripService_FinishTrip_FullMethodName, err)
	}

	tripID, err := convert.ParseUUID("trip_id", req.GetTripId())
	if err != nil {
		return nil, domainerror.Status(ctx, h.logger, tripv1.TripService_FinishTrip_FullMethodName, err)
	}

	finished, err := h.useCase.Execute(ctx, tripID)
	if err != nil {
		return nil, domainerror.Status(ctx, h.logger, tripv1.TripService_FinishTrip_FullMethodName, err)
	}

	return convert.TripToProto(finished), nil
}
