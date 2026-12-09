package convert_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	domaintrip "github.com/aquamarine66/tripgo-course/internal/domain/trip"
	tripv1 "github.com/aquamarine66/tripgo-course/internal/generated/trip/v1"
	"github.com/aquamarine66/tripgo-course/internal/grpc/trip/convert"
	"github.com/aquamarine66/tripgo-course/internal/model"
)

func TestTripConversion_RoundTripAndZeroFields(t *testing.T) {
	t.Parallel()

	started := time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)
	finished := started.Add(15 * time.Minute)
	lastPos := started.Add(10 * time.Minute)

	t.Run("full trip with timestamps", func(t *testing.T) {
		t.Parallel()

		src := &model.Trip{
			ID:             uuid.New(),
			UserID:         uuid.New(),
			DriverID:       uuid.New(),
			Status:         string(domaintrip.StatusCompleted),
			Price:          1450,
			StartLat:       59.9398,
			StartLng:       30.3146,
			EndLat:         59.9290,
			EndLng:         30.3626,
			StartedAt:      started,
			FinishedAt:     &finished,
			LastPositionAt: &lastPos,
		}

		pb := convert.TripToProto(src)
		if pb.GetStatus() != tripv1.TripStatus_TRIP_STATUS_COMPLETED {
			t.Fatalf("status=%v, want COMPLETED", pb.GetStatus())
		}
		if pb.GetFinishedAt() == nil || pb.GetLastPositionAt() == nil {
			t.Fatal("expected non-nil FinishedAt and LastPositionAt")
		}

		back, err := convert.ProtoToTrip(pb)
		if err != nil {
			t.Fatalf("ProtoToTrip() error: %v", err)
		}
		if back.ID != src.ID || back.UserID != src.UserID || back.DriverID != src.DriverID ||
			back.Price != src.Price || back.Status != src.Status ||
			!back.StartedAt.Equal(src.StartedAt) ||
			back.FinishedAt == nil || !back.FinishedAt.Equal(finished) ||
			back.LastPositionAt == nil || !back.LastPositionAt.Equal(lastPos) {
			t.Fatalf("round-trip mismatch: got %+v, want %+v", back, src)
		}
	})

	t.Run("nil and zero timestamps stay nil", func(t *testing.T) {
		t.Parallel()

		zeroTime := time.Time{}
		src := &model.Trip{
			ID:             uuid.New(),
			UserID:         uuid.New(),
			DriverID:       uuid.New(),
			Status:         string(domaintrip.StatusActive),
			Price:          500,
			StartLat:       59.9,
			StartLng:       30.3,
			EndLat:         59.91,
			EndLng:         30.31,
			StartedAt:      zeroTime,
			FinishedAt:     nil,
			LastPositionAt: &zeroTime,
		}

		pb := convert.TripToProto(src)
		if pb.GetStartedAt() != nil || pb.GetFinishedAt() != nil || pb.GetLastPositionAt() != nil {
			t.Fatalf("expected nil timestamps for zero/nil times, got started=%v finished=%v lastPos=%v",
				pb.GetStartedAt(), pb.GetFinishedAt(), pb.GetLastPositionAt())
		}

		back, err := convert.ProtoToTrip(pb)
		if err != nil {
			t.Fatalf("ProtoToTrip() error: %v", err)
		}
		if !back.StartedAt.IsZero() || back.FinishedAt != nil || back.LastPositionAt != nil {
			t.Fatalf("expected zero/nil timestamps after back conversion: %+v", back)
		}
	})
}

func TestConvert_ValidationErrors(t *testing.T) {
	t.Parallel()

	if _, err := convert.ParseUUID("trip_id", "not-a-uuid"); err == nil {
		t.Fatal("expected error for invalid UUID")
	}
	if _, err := convert.ParseUUID("trip_id", uuid.Nil.String()); err == nil {
		t.Fatal("expected error for nil UUID")
	}

	_, err := convert.CreateRequestToInput(&tripv1.CreateTripRequest{
		UserId:   uuid.NewString(),
		DriverId: uuid.NewString(),
	})
	var valErr *domaintrip.ValidationError
	if !errors.As(err, &valErr) {
		t.Fatalf("expected ValidationError for missing points, got %v", err)
	}

	_, err = convert.AddPositionRequestToInput(&tripv1.AddPositionRequest{
		TripId: uuid.NewString(),
	})
	if !errors.As(err, &valErr) {
		t.Fatalf("expected ValidationError for missing coordinates, got %v", err)
	}
}
