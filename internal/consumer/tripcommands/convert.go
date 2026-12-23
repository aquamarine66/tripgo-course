package tripcommands

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"

	domaintrip "github.com/aquamarine66/tripgo-course/internal/domain/trip"
	"github.com/aquamarine66/tripgo-course/internal/model"
)

type commandCoordinates struct {
	Latitude  *float64 `json:"latitude"`
	Longitude *float64 `json:"longitude"`
}

type createTripPayload struct {
	CommandID  string              `json:"command_id"`
	UserID     string              `json:"user_id"`
	DriverID   string              `json:"driver_id"`
	StartPoint *commandCoordinates `json:"start_point"`
	EndPoint   *commandCoordinates `json:"end_point"`
	Price      *int64              `json:"price"`
	IssuedAt   *time.Time          `json:"issued_at"`
}

// разбираем json-команду создания поездки; неизвестные поля по контракту молча пропускаем
func decodeCreateTripCommand(raw []byte) (model.CreateTripCommand, error) {
	if len(raw) == 0 {
		return model.CreateTripCommand{}, domaintrip.NewValidationError("payload", "payload is empty")
	}

	var payload createTripPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return model.CreateTripCommand{}, err
	}

	commandID, err := parseRequiredUUID("command_id", payload.CommandID)
	if err != nil {
		return model.CreateTripCommand{}, err
	}
	userID, err := parseRequiredUUID("user_id", payload.UserID)
	if err != nil {
		return model.CreateTripCommand{}, err
	}
	driverID, err := parseRequiredUUID("driver_id", payload.DriverID)
	if err != nil {
		return model.CreateTripCommand{}, err
	}

	if payload.StartPoint == nil || payload.StartPoint.Latitude == nil || payload.StartPoint.Longitude == nil {
		return model.CreateTripCommand{}, domaintrip.NewValidationError("start_point", "start_point latitude and longitude are required")
	}
	if payload.EndPoint == nil || payload.EndPoint.Latitude == nil || payload.EndPoint.Longitude == nil {
		return model.CreateTripCommand{}, domaintrip.NewValidationError("end_point", "end_point latitude and longitude are required")
	}
	if payload.Price == nil {
		return model.CreateTripCommand{}, domaintrip.NewValidationError("price", "price is required")
	}
	if payload.IssuedAt == nil || payload.IssuedAt.IsZero() {
		return model.CreateTripCommand{}, domaintrip.NewValidationError("issued_at", "issued_at is required")
	}

	return model.CreateTripCommand{
		CommandID: commandID,
		UserID:    userID,
		DriverID:  driverID,
		StartLat:  *payload.StartPoint.Latitude,
		StartLng:  *payload.StartPoint.Longitude,
		EndLat:    *payload.EndPoint.Latitude,
		EndLng:    *payload.EndPoint.Longitude,
		Price:     *payload.Price,
		IssuedAt:  payload.IssuedAt.UTC(),
	}, nil
}

func parseRequiredUUID(field, raw string) (uuid.UUID, error) {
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
