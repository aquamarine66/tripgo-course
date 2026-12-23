package trip

import (
	"errors"
	"fmt"
)

// доменные ошибки поездки, без привязки к транспортным статусам и кодам бд
var (
	ErrTripNotFound  = errors.New("trip not found")
	ErrTripCompleted = errors.New("trip already completed")
	ErrDriverBusy    = errors.New("driver already has an active trip")
)

// ошибка проверки входных данных с указанием конкретного поля и причины
type ValidationError struct {
	Field  string
	Reason string
}

// создаём ошибку валидации для конкретного поля
func NewValidationError(field, reason string) *ValidationError {
	return &ValidationError{
		Field:  field,
		Reason: reason,
	}
}

func (e *ValidationError) Error() string {
	if e.Field == "" {
		return e.Reason
	}
	return fmt.Sprintf("%s: %s", e.Field, e.Reason)
}
