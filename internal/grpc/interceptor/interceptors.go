package interceptor

import (
	"context"
	"log/slog"
	"runtime/debug"
	"time"

	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// наблюдатель длительности входящих grpc-вызовов
type serverMetrics interface {
	ObserveRPCServerDuration(ctx context.Context, seconds float64, method, statusCode string)
}

// перехватываем паники в unary-ручках, пишем стектрейс в лог и возвращаем Internal
func RecoverUnary(logger *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
		defer func() {
			if p := recover(); p != nil {
				if logger != nil {
					logger.ErrorContext(ctx, "grpc panic recovered",
						"method", info.FullMethod,
						"panic", p,
						"stack", string(debug.Stack()),
					)
				}
				trace.SpanFromContext(ctx).RecordError(status.Error(codes.Internal, "panic"))
				err = status.Error(codes.Internal, "internal server error")
			}
		}()
		return handler(ctx, req)
	}
}

// перехватываем паники в потоковых grpc-ручках
func RecoverStream(logger *slog.Logger) grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) (err error) {
		defer func() {
			if p := recover(); p != nil {
				if logger != nil {
					logger.ErrorContext(ss.Context(), "grpc stream panic recovered",
						"method", info.FullMethod,
						"panic", p,
						"stack", string(debug.Stack()),
					)
				}
				trace.SpanFromContext(ss.Context()).RecordError(status.Error(codes.Internal, "panic"))
				err = status.Error(codes.Internal, "internal server error")
			}
		}()
		return handler(srv, ss)
	}
}

// пишем одну итоговую запись в slog на каждый unary grpc-запрос с trace_id и span_id из контекста
func LoggingUnary(logger *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		started := time.Now()
		resp, err := handler(ctx, req)

		if logger != nil {
			code := status.Code(err)
			attrs := []any{
				"method", info.FullMethod,
				"grpc_code", code.String(),
				"duration_ms", time.Since(started).Milliseconds(),
			}
			if code == codes.Internal || code == codes.Unknown || code == codes.Unavailable {
				logger.ErrorContext(ctx, "grpc request handled", attrs...)
			} else {
				logger.InfoContext(ctx, "grpc request handled", attrs...)
			}
		}

		return resp, err
	}
}

// логируем завершение потокового grpc-вызова
func LoggingStream(logger *slog.Logger) grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		started := time.Now()
		err := handler(srv, ss)

		if logger != nil {
			code := status.Code(err)
			attrs := []any{
				"method", info.FullMethod,
				"grpc_code", code.String(),
				"duration_ms", time.Since(started).Milliseconds(),
			}
			if code == codes.Internal || code == codes.Unknown || code == codes.Unavailable {
				logger.ErrorContext(ss.Context(), "grpc stream handled", attrs...)
			} else {
				logger.InfoContext(ss.Context(), "grpc stream handled", attrs...)
			}
		}

		return err
	}
}

// записываем длительность входящего unary grpc-вызова в метрику rpc.server.duration
func MetricsUnary(m serverMetrics) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		started := time.Now()
		resp, err := handler(ctx, req)
		if m != nil {
			m.ObserveRPCServerDuration(ctx, time.Since(started).Seconds(), info.FullMethod, status.Code(err).String())
		}
		return resp, err
	}
}

// записываем длительность потокового grpc-вызова в метрику rpc.server.duration
func MetricsStream(m serverMetrics) grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		started := time.Now()
		err := handler(srv, ss)
		if m != nil {
			m.ObserveRPCServerDuration(ss.Context(), time.Since(started).Seconds(), info.FullMethod, status.Code(err).String())
		}
		return err
	}
}
