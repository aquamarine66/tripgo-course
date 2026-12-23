package convert

import (
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	domaintrip "github.com/aquamarine66/tripgo-course/internal/domain/trip"
	tripv1 "github.com/aquamarine66/tripgo-course/internal/generated/trip/v1"
	"github.com/aquamarine66/tripgo-course/internal/model"
)

// разбираем строку uuid и проверяем, что она не пустая и не нулевая
func ParseUUID(field, raw string) (uuid.UUID, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return uuid.Nil, domaintrip.NewValidationError(field, field+" is required")
	}
	id, err := uuid.Parse(trimmed)
	if err != nil {
		return uuid.Nil, domaintrip.NewValidationError(field, field+" must be a valid UUID")
	}
	if id == uuid.Nil {
		return uuid.Nil, domaintrip.NewValidationError(field, field+" must be a non-empty UUID")
	}
	return id, nil
}

// переводим время в proto Timestamp; нулевое время и nil превращаем в nil
func TimestampFromTime(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t.UTC())
}

// переводим указатель на время в proto Timestamp
func TimestampFromPtr(t *time.Time) *timestamppb.Timestamp {
	if t == nil || t.IsZero() {
		return nil
	}
	return timestamppb.New(t.UTC())
}

// достаём время в utc из proto Timestamp; nil даёт нулевое time.Time
func TimeFromTimestamp(field string, ts *timestamppb.Timestamp) (time.Time, error) {
	if ts == nil {
		return time.Time{}, nil
	}
	if !ts.IsValid() {
		return time.Time{}, domaintrip.NewValidationError(field, field+" is invalid timestamp")
	}
	return ts.AsTime().UTC(), nil
}

// конвертируем запрос создания поездки из proto в входную структуру юзкейса
func CreateRequestToInput(req *tripv1.CreateTripRequest) (model.CreateTripInput, error) {
	if req == nil {
		return model.CreateTripInput{}, domaintrip.NewValidationError("", "request is required")
	}
	userID, err := ParseUUID("user_id", req.GetUserId())
	if err != nil {
		return model.CreateTripInput{}, err
	}
	driverID, err := ParseUUID("driver_id", req.GetDriverId())
	if err != nil {
		return model.CreateTripInput{}, err
	}
	if req.GetStartPoint() == nil {
		return model.CreateTripInput{}, domaintrip.NewValidationError("start_point", "start_point is required")
	}
	if req.GetEndPoint() == nil {
		return model.CreateTripInput{}, domaintrip.NewValidationError("end_point", "end_point is required")
	}

	return model.CreateTripInput{
		UserID:   userID,
		DriverID: driverID,
		Price:    req.GetPrice(),
		StartLat: req.GetStartPoint().GetLatitude(),
		StartLng: req.GetStartPoint().GetLongitude(),
		EndLat:   req.GetEndPoint().GetLatitude(),
		EndLng:   req.GetEndPoint().GetLongitude(),
	}, nil
}

// конвертируем запрос добавления координаты из proto во входную структуру юзкейса
func AddPositionRequestToInput(req *tripv1.AddPositionRequest) (model.CreatePositionInput, error) {
	if req == nil {
		return model.CreatePositionInput{}, domaintrip.NewValidationError("", "request is required")
	}
	tripID, err := ParseUUID("trip_id", req.GetTripId())
	if err != nil {
		return model.CreatePositionInput{}, err
	}
	if req.GetCoordinates() == nil {
		return model.CreatePositionInput{}, domaintrip.NewValidationError("coordinates", "coordinates is required")
	}
	if req.GetRecordedAt() == nil {
		return model.CreatePositionInput{}, domaintrip.NewValidationError("recorded_at", "recorded_at is required")
	}
	recordedAt, err := TimeFromTimestamp("recorded_at", req.GetRecordedAt())
	if err != nil {
		return model.CreatePositionInput{}, err
	}

	return model.CreatePositionInput{
		TripID:     tripID,
		Latitude:   req.GetCoordinates().GetLatitude(),
		Longitude:  req.GetCoordinates().GetLongitude(),
		RecordedAt: recordedAt,
	}, nil
}

// конвертируем межслойную модель поездки в proto-сообщение Trip
func TripToProto(t *model.Trip) *tripv1.Trip {
	if t == nil {
		return nil
	}

	return &tripv1.Trip{
		Id:       t.ID.String(),
		UserId:   t.UserID.String(),
		DriverId: t.DriverID.String(),
		StartPoint: &tripv1.Coordinates{
			Latitude:  t.StartLat,
			Longitude: t.StartLng,
		},
		EndPoint: &tripv1.Coordinates{
			Latitude:  t.EndLat,
			Longitude: t.EndLng,
		},
		Price:          t.Price,
		Status:         statusToProto(t.Status),
		StartedAt:      TimestampFromTime(t.StartedAt),
		FinishedAt:     TimestampFromPtr(t.FinishedAt),
		LastPositionAt: TimestampFromPtr(t.LastPositionAt),
	}
}

// конвертируем proto-сообщение Trip обратно в межслойную модель
func ProtoToTrip(p *tripv1.Trip) (*model.Trip, error) {
	if p == nil {
		return nil, domaintrip.NewValidationError("", "trip is required")
	}
	id, err := ParseUUID("id", p.GetId())
	if err != nil {
		return nil, err
	}
	userID, err := ParseUUID("user_id", p.GetUserId())
	if err != nil {
		return nil, err
	}
	driverID, err := ParseUUID("driver_id", p.GetDriverId())
	if err != nil {
		return nil, err
	}
	if p.GetStartPoint() == nil || p.GetEndPoint() == nil {
		return nil, domaintrip.NewValidationError("coordinates", "start_point and end_point are required")
	}

	startedAt, err := TimeFromTimestamp("started_at", p.GetStartedAt())
	if err != nil {
		return nil, err
	}

	var finishedAt *time.Time
	if p.GetFinishedAt() != nil {
		ft, err := TimeFromTimestamp("finished_at", p.GetFinishedAt())
		if err != nil {
			return nil, err
		}
		finishedAt = &ft
	}

	var lastPosAt *time.Time
	if p.GetLastPositionAt() != nil {
		lt, err := TimeFromTimestamp("last_position_at", p.GetLastPositionAt())
		if err != nil {
			return nil, err
		}
		lastPosAt = &lt
	}

	return &model.Trip{
		ID:             id,
		UserID:         userID,
		DriverID:       driverID,
		Status:         protoToStatus(p.GetStatus()),
		Price:          p.GetPrice(),
		StartLat:       p.GetStartPoint().GetLatitude(),
		StartLng:       p.GetStartPoint().GetLongitude(),
		EndLat:         p.GetEndPoint().GetLatitude(),
		EndLng:         p.GetEndPoint().GetLongitude(),
		StartedAt:      startedAt,
		FinishedAt:     finishedAt,
		LastPositionAt: lastPosAt,
	}, nil
}

// конвертируем точку маршрута в proto-сообщение Position
func PositionToProto(pos model.TripPosition) *tripv1.Position {
	return &tripv1.Position{
		Id:     pos.ID,
		TripId: pos.TripID.String(),
		Coordinates: &tripv1.Coordinates{
			Latitude:  pos.Latitude,
			Longitude: pos.Longitude,
		},
		RecordedAt: TimestampFromTime(pos.RecordedAt),
	}
}

func statusToProto(s string) tripv1.TripStatus {
	switch domaintrip.Status(s) {
	case domaintrip.StatusActive:
		return tripv1.TripStatus_TRIP_STATUS_ACTIVE
	case domaintrip.StatusCompleted:
		return tripv1.TripStatus_TRIP_STATUS_COMPLETED
	default:
		return tripv1.TripStatus_TRIP_STATUS_UNSPECIFIED
	}
}

func protoToStatus(s tripv1.TripStatus) string {
	switch s {
	case tripv1.TripStatus_TRIP_STATUS_ACTIVE:
		return string(domaintrip.StatusActive)
	case tripv1.TripStatus_TRIP_STATUS_COMPLETED:
		return string(domaintrip.StatusCompleted)
	default:
		return ""
	}
}
