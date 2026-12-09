package watchpositions

import (
	"log/slog"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	domaintrip "github.com/aquamarine66/tripgo-course/internal/domain/trip"
	tripv1 "github.com/aquamarine66/tripgo-course/internal/generated/trip/v1"
	"github.com/aquamarine66/tripgo-course/internal/grpc/domainerror"
	"github.com/aquamarine66/tripgo-course/internal/grpc/trip/convert"
)

// обрабатывает потоковый grpc-вызов WatchTripPositions для подписки на новые координаты поездки
type Handler struct {
	getTrip tripGetter
	hub     positionHub
	logger  *slog.Logger
}

// собираем grpc-хендлер стриминга координат
func New(getTrip tripGetter, hub positionHub, logger *slog.Logger) *Handler {
	return &Handler{
		getTrip: getTrip,
		hub:     hub,
		logger:  logger,
	}
}

// подписываем клиента на живые координаты активной поездки и держим стрим до её завершения или отключения
func (h *Handler) Handle(
	req *tripv1.WatchTripPositionsRequest,
	stream grpc.ServerStreamingServer[tripv1.Position],
) error {
	ctx := stream.Context()
	if req == nil {
		err := domaintrip.NewValidationError("", "request is required")
		return domainerror.Status(ctx, h.logger, tripv1.TripService_WatchTripPositions_FullMethodName, err)
	}

	tripID, err := convert.ParseUUID("trip_id", req.GetTripId())
	if err != nil {
		return domainerror.Status(ctx, h.logger, tripv1.TripService_WatchTripPositions_FullMethodName, err)
	}

	// подписываемся до чтения поездки из базы, чтобы не пропустить завершение на границе проверок
	ch, unsubscribe, ok := h.hub.Subscribe(tripID)
	if !ok {
		return status.Error(codes.Unavailable, "position stream is shutting down")
	}
	defer unsubscribe()

	found, err := h.getTrip.Execute(ctx, tripID)
	if err != nil {
		return domainerror.Status(ctx, h.logger, tripv1.TripService_WatchTripPositions_FullMethodName, err)
	}
	if domaintrip.Status(found.Status) != domaintrip.StatusActive {
		return domainerror.Status(
			ctx,
			h.logger,
			tripv1.TripService_WatchTripPositions_FullMethodName,
			domaintrip.ErrTripCompleted,
		)
	}

	// сразу отдаём начальные заголовки, чтобы клиент знал о готовности подписки
	if err := stream.SendHeader(nil); err != nil {
		return err
	}

	for {
		select {
		case <-ctx.Done():
			return status.FromContextError(ctx.Err()).Err()
		case pos, open := <-ch:
			if !open {
				return nil
			}
			if err := stream.Send(convert.PositionToProto(pos)); err != nil {
				return err
			}
		}
	}
}
