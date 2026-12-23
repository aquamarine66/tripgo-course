package addposition

import (
	"context"
	"log/slog"

	tripv1 "github.com/aquamarine66/tripgo-course/internal/generated/trip/v1"
	"github.com/aquamarine66/tripgo-course/internal/grpc/domainerror"
	"github.com/aquamarine66/tripgo-course/internal/grpc/trip/convert"
)

// обрабатывает grpc-вызов AddPosition через общий юзкейс сохранения координаты
type Handler struct {
	useCase useCase
	logger  *slog.Logger
}

// собираем grpc-хендлер добавления координаты
func New(uc useCase, logger *slog.Logger) *Handler {
	return &Handler{
		useCase: uc,
		logger:  logger,
	}
}

// сохраняем новую координату поездки и отдаём созданную точку
func (h *Handler) Handle(ctx context.Context, req *tripv1.AddPositionRequest) (*tripv1.Position, error) {
	in, err := convert.AddPositionRequestToInput(req)
	if err != nil {
		return nil, domainerror.Status(ctx, h.logger, tripv1.TripService_AddPosition_FullMethodName, err)
	}

	saved, err := h.useCase.Execute(ctx, in)
	if err != nil {
		return nil, domainerror.Status(ctx, h.logger, tripv1.TripService_AddPosition_FullMethodName, err)
	}

	return convert.PositionToProto(*saved), nil
}
