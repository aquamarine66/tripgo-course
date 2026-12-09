package domainerror

import (
	"context"
	"errors"
	"log/slog"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	domaintrip "github.com/aquamarine66/tripgo-course/internal/domain/trip"
)

// переводим доменные и валидационные ошибки в grpc-статусы без утечки внутренних деталей
func Status(ctx context.Context, logger *slog.Logger, method string, err error) error {
	var valErr *domaintrip.ValidationError

	switch {
	case errors.As(err, &valErr):
		return status.Error(codes.InvalidArgument, valErr.Error())
	case errors.Is(err, domaintrip.ErrTripNotFound):
		return status.Error(codes.NotFound, "trip was not found")
	case errors.Is(err, domaintrip.ErrTripCompleted):
		return status.Error(codes.FailedPrecondition, "operation is not allowed for a completed trip")
	case errors.Is(err, domaintrip.ErrDriverBusy):
		return status.Error(codes.AlreadyExists, "driver already has an active trip")
	default:
		if logger != nil {
			logger.ErrorContext(ctx, "internal grpc error",
				"method", method,
				"error", err,
			)
		}
		return status.Error(codes.Internal, "internal server error")
	}
}
