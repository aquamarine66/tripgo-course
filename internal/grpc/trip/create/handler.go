package create

import (
	"context"
	"log/slog"

	tripv1 "github.com/aquamarine66/tripgo-course/internal/generated/trip/v1"
	"github.com/aquamarine66/tripgo-course/internal/grpc/domainerror"
	"github.com/aquamarine66/tripgo-course/internal/grpc/trip/convert"
)

// обрабатывает grpc-вызов CreateTrip через общий юзкейс создания поездки
type Handler struct {
	useCase useCase
	logger  *slog.Logger
}

// собираем grpc-хендлер создания поездки
func New(uc useCase, logger *slog.Logger) *Handler {
	return &Handler{
		useCase: uc,
		logger:  logger,
	}
}

// валидируем входящий proto-запрос, создаём поездку и возвращаем её в proto-формате
func (h *Handler) Handle(ctx context.Context, req *tripv1.CreateTripRequest) (*tripv1.Trip, error) {
	in, err := convert.CreateRequestToInput(req)
	if err != nil {
		return nil, domainerror.Status(ctx, h.logger, tripv1.TripService_CreateTrip_FullMethodName, err)
	}

	created, err := h.useCase.Execute(ctx, in)
	if err != nil {
		return nil, domainerror.Status(ctx, h.logger, tripv1.TripService_CreateTrip_FullMethodName, err)
	}

	return convert.TripToProto(created), nil
}
