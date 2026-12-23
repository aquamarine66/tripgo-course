//go:generate go tool mockgen -source ${GOFILE} -destination mocks_test.go -package ${GOPACKAGE}_test
package tripcommands

import (
	"context"

	"github.com/aquamarine66/tripgo-course/internal/infra/kafka"
	"github.com/aquamarine66/tripgo-course/internal/model"
	"github.com/aquamarine66/tripgo-course/internal/usecase/trip/createfromcommand"
)

type (
	createFromCommandUseCase interface {
		Execute(ctx context.Context, cmd model.CreateTripCommand) (createfromcommand.Result, error)
	}

	dlqWriter interface {
		WriteDLQ(ctx context.Context, rec kafka.DLQRecord) error
	}

	commandMetrics interface {
		IncCommandConsumed(ctx context.Context, result string)
	}
)
