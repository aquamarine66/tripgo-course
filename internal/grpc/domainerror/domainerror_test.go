package domainerror_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	domaintrip "github.com/aquamarine66/tripgo-course/internal/domain/trip"
	"github.com/aquamarine66/tripgo-course/internal/grpc/domainerror"
)

func TestStatus_Mapping(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		err      error
		wantCode codes.Code
	}{
		{
			name:     "validation error maps to InvalidArgument",
			err:      domaintrip.NewValidationError("price", "must be non-negative"),
			wantCode: codes.InvalidArgument,
		},
		{
			name:     "wrapped ErrTripNotFound maps to NotFound",
			err:      fmt.Errorf("get trip: %w", domaintrip.ErrTripNotFound),
			wantCode: codes.NotFound,
		},
		{
			name:     "wrapped ErrTripCompleted maps to FailedPrecondition",
			err:      fmt.Errorf("finish trip: %w", domaintrip.ErrTripCompleted),
			wantCode: codes.FailedPrecondition,
		},
		{
			name:     "wrapped ErrDriverBusy maps to AlreadyExists",
			err:      fmt.Errorf("create trip: %w", domaintrip.ErrDriverBusy),
			wantCode: codes.AlreadyExists,
		},
		{
			name:     "internal error maps to Internal without leaking details",
			err:      errors.New("pq: SELECT * FROM secret_table"),
			wantCode: codes.Internal,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			grpcErr := domainerror.Status(t.Context(), nil, "/tripgo.trip.v1.TripService/Test", tc.err)
			st, ok := status.FromError(grpcErr)
			if !ok {
				t.Fatalf("expected gRPC status error, got %v", grpcErr)
			}
			if st.Code() != tc.wantCode {
				t.Fatalf("code=%v, want %v", st.Code(), tc.wantCode)
			}
			if tc.wantCode == codes.Internal && strings.Contains(st.Message(), "secret_table") {
				t.Fatalf("internal error leaked into gRPC message: %s", st.Message())
			}
		})
	}
}
