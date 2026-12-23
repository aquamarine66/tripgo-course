//go:build integration

package trip_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	domaintrip "github.com/aquamarine66/tripgo-course/internal/domain/trip"
)

func TestRepository_ProcessedCommands_IdempotentAndAtomicRollback(t *testing.T) {
	pool, txm, repo := setupIntegrationDeps(t)

	cmdID := uuid.New()
	tr := makeSampleTrip(uuid.New())
	cleanupTrip(t, pool, tr.ID)

	// 1. проверяем, что откат транзакции откатывает и trips, и processed_commands
	errSentinel := errors.New("abort transaction")
	err := txm.Do(context.Background(), func(ctx context.Context) error {
		if err := repo.Save(ctx, tr); err != nil {
			return err
		}
		inserted, err := repo.SaveProcessedCommand(ctx, cmdID, tr.ID)
		if err != nil {
			return err
		}
		if !inserted {
			t.Fatal("expected SaveProcessedCommand to insert first row")
		}
		return errSentinel
	})
	if !errors.Is(err, errSentinel) {
		t.Fatalf("expected errSentinel, got %v", err)
	}

	processed, err := repo.IsCommandProcessed(context.Background(), cmdID)
	if err != nil {
		t.Fatalf("IsCommandProcessed() error: %v", err)
	}
	if processed {
		t.Fatal("expected processed_commands insert to be rolled back with transaction")
	}

	// 2. при успешном коммите повторная вставка того же command_id возвращает false
	err = txm.Do(context.Background(), func(ctx context.Context) error {
		if err := repo.Save(ctx, tr); err != nil {
			return err
		}
		inserted, err := repo.SaveProcessedCommand(ctx, cmdID, tr.ID)
		if err != nil {
			return err
		}
		if !inserted {
			t.Fatal("expected SaveProcessedCommand to return true")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("commit failed: %v", err)
	}

	processed, err = repo.IsCommandProcessed(context.Background(), cmdID)
	if err != nil {
		t.Fatalf("IsCommandProcessed() error: %v", err)
	}
	if !processed {
		t.Fatal("expected command to be marked as processed")
	}

	insertedAgain, err := repo.SaveProcessedCommand(context.Background(), cmdID, tr.ID)
	if err != nil {
		t.Fatalf("second SaveProcessedCommand() error: %v", err)
	}
	if insertedAgain {
		t.Fatal("expected second SaveProcessedCommand for same command_id to return false")
	}

	if _, err := repo.GetByID(context.Background(), tr.ID); errors.Is(err, domaintrip.ErrTripNotFound) {
		t.Fatal("expected committed trip to exist in db")
	}
}
