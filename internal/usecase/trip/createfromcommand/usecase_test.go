package createfromcommand_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/mock/gomock"

	domaintrip "github.com/aquamarine66/tripgo-course/internal/domain/trip"
	"github.com/aquamarine66/tripgo-course/internal/model"
	"github.com/aquamarine66/tripgo-course/internal/usecase/trip/createfromcommand"
)

func validCmd() model.CreateTripCommand {
	return model.CreateTripCommand{
		CommandID: uuid.New(),
		UserID:    uuid.New(),
		DriverID:  uuid.New(),
		StartLat:  59.9398,
		StartLng:  30.3146,
		EndLat:    59.9290,
		EndLng:    30.3626,
		Price:     1450,
		IssuedAt:  time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC),
	}
}

func TestUseCase_Execute_Success(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	repo := NewMockcommandRepository(ctrl)
	creator := NewMocktripCreator(ctrl)
	txm := NewMocktxManager(ctrl)

	cmd := validCmd()
	createdTrip := &model.Trip{
		ID:       uuid.New(),
		UserID:   cmd.UserID,
		DriverID: cmd.DriverID,
		Price:    cmd.Price,
		Status:   string(domaintrip.StatusActive),
	}

	txm.EXPECT().Do(gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, fn func(context.Context) error) error {
			return fn(ctx)
		})

	gomock.InOrder(
		repo.EXPECT().IsCommandProcessed(gomock.Any(), cmd.CommandID).Return(false, nil),
		creator.EXPECT().Execute(gomock.Any(), model.CreateTripInput{
			UserID:   cmd.UserID,
			DriverID: cmd.DriverID,
			Price:    cmd.Price,
			StartLat: cmd.StartLat,
			StartLng: cmd.StartLng,
			EndLat:   cmd.EndLat,
			EndLng:   cmd.EndLng,
		}).Return(createdTrip, nil),
		repo.EXPECT().SaveProcessedCommand(gomock.Any(), cmd.CommandID, createdTrip.ID).Return(true, nil),
	)

	uc := createfromcommand.New(repo, creator, txm)
	res, err := uc.Execute(t.Context(), cmd)
	if err != nil {
		t.Fatalf("Execute() error: %v", err)
	}
	if res.Duplicate {
		t.Fatal("expected Duplicate=false")
	}
	if res.Trip == nil || res.Trip.ID != createdTrip.ID {
		t.Fatalf("unexpected trip: %+v", res.Trip)
	}
}

func TestUseCase_Execute_DuplicateSkipsCreate(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	repo := NewMockcommandRepository(ctrl)
	creator := NewMocktripCreator(ctrl)
	txm := NewMocktxManager(ctrl)

	cmd := validCmd()

	txm.EXPECT().Do(gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, fn func(context.Context) error) error {
			return fn(ctx)
		})
	repo.EXPECT().IsCommandProcessed(gomock.Any(), cmd.CommandID).Return(true, nil)

	uc := createfromcommand.New(repo, creator, txm)
	res, err := uc.Execute(t.Context(), cmd)
	if err != nil {
		t.Fatalf("Execute() error: %v", err)
	}
	if !res.Duplicate {
		t.Fatal("expected Duplicate=true")
	}
	if res.Trip != nil {
		t.Fatalf("expected Trip=nil on duplicate, got %+v", res.Trip)
	}
}

func TestUseCase_Execute_DriverBusyPropagatesError(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	repo := NewMockcommandRepository(ctrl)
	creator := NewMocktripCreator(ctrl)
	txm := NewMocktxManager(ctrl)

	cmd := validCmd()

	txm.EXPECT().Do(gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, fn func(context.Context) error) error {
			return fn(ctx)
		})
	repo.EXPECT().IsCommandProcessed(gomock.Any(), cmd.CommandID).Return(false, nil)
	creator.EXPECT().Execute(gomock.Any(), gomock.Any()).Return(nil, domaintrip.ErrDriverBusy)

	uc := createfromcommand.New(repo, creator, txm)
	_, err := uc.Execute(t.Context(), cmd)
	if !errors.Is(err, domaintrip.ErrDriverBusy) {
		t.Fatalf("expected ErrDriverBusy, got %v", err)
	}
}

func TestUseCase_Execute_InvalidCommand(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	uc := createfromcommand.New(NewMockcommandRepository(ctrl), NewMocktripCreator(ctrl), NewMocktxManager(ctrl))

	bad := validCmd()
	bad.CommandID = uuid.Nil
	_, err := uc.Execute(t.Context(), bad)
	var valErr *domaintrip.ValidationError
	if !errors.As(err, &valErr) {
		t.Fatalf("expected ValidationError for nil command_id, got %v", err)
	}

	bad2 := validCmd()
	bad2.IssuedAt = time.Time{}
	_, err = uc.Execute(t.Context(), bad2)
	if !errors.As(err, &valErr) {
		t.Fatalf("expected ValidationError for zero issued_at, got %v", err)
	}
}
