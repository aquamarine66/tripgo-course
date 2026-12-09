//go:build integration

package kafka_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/aquamarine66/tripgo-course/internal/consumer/tripcommands"
	"github.com/aquamarine66/tripgo-course/internal/infra/kafka"
	"github.com/aquamarine66/tripgo-course/internal/infra/postgres/transaction"
	triprepo "github.com/aquamarine66/tripgo-course/internal/repository/trip"
	"github.com/aquamarine66/tripgo-course/internal/usecase/trip/create"
	"github.com/aquamarine66/tripgo-course/internal/usecase/trip/createfromcommand"
)

func TestConsumerAndProducer_Integration(t *testing.T) {
	rawBrokers := strings.TrimSpace(os.Getenv("BROKER_BROKERS"))
	dbURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if rawBrokers == "" || dbURL == "" {
		t.Skip("BROKER_BROKERS and DATABASE_URL are required for kafka integration test")
	}

	brokers := strings.Split(rawBrokers, ",")
	for i := range brokers {
		brokers[i] = strings.TrimSpace(brokers[i])
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dbURL)
	require.NoError(t, err)
	defer pool.Close()

	suffix := uuid.NewString()[:8]
	eventsTopic := "test.trip.events." + suffix
	commandsTopic := "test.trip.commands." + suffix
	dlqTopic := "test.trip.commands.dlq." + suffix
	group := "test-trip-service-" + suffix

	adminClient, err := kgo.NewClient(kgo.SeedBrokers(brokers...))
	require.NoError(t, err)
	defer adminClient.Close()

	adm := kadm.NewClient(adminClient)
	_, err = adm.CreateTopics(ctx, 3, 1, nil, eventsTopic, commandsTopic, dlqTopic)
	require.NoError(t, err)
	t.Cleanup(func() {
		delCtx, delCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer delCancel()
		_, _ = adm.DeleteTopics(delCtx, eventsTopic, commandsTopic, dlqTopic)
	})

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	tp := sdktrace.NewTracerProvider()
	defer func() { _ = tp.Shutdown(context.Background()) }()

	repo := triprepo.New(pool, 3*time.Second)
	txMgr := transaction.NewManager(pool)
	createUC := create.New(repo, txMgr, nil, logger)
	uc := createfromcommand.New(repo, createUC, txMgr)

	producer, err := kafka.NewProducer(kafka.ProducerConfig{
		Brokers:     brokers,
		EventsTopic: eventsTopic,
		DLQTopic:    dlqTopic,
		Tracer:      tp.Tracer("integration-test"),
		Propagator:  propagation.TraceContext{},
		Logger:      logger,
	})
	require.NoError(t, err)
	defer producer.Close()

	handler := tripcommands.New(
		uc,
		producer,
		nil,
		tp.Tracer("integration-test"),
		propagation.TraceContext{},
		logger,
	)

	consumer, err := kafka.NewConsumer(kafka.ConsumerConfig{
		Brokers:     brokers,
		Topic:       commandsTopic,
		Group:       group,
		Handler:     handler,
		Logger:      logger,
		LagInterval: time.Second,
	})
	require.NoError(t, err)

	runCtx, cancelConsumer := context.WithCancel(ctx)
	consumerDone := make(chan error, 1)
	go func() {
		consumerDone <- consumer.Run(runCtx)
	}()
	defer func() {
		cancelConsumer()
		require.NoError(t, <-consumerDone)
	}()

	cmdID := uuid.New()
	userID := uuid.New()
	driverID := uuid.New()
	driver2ID := uuid.New()
	cmd2ID := uuid.New()

	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanCancel()
		_, _ = pool.Exec(cleanCtx, "DELETE FROM processed_commands WHERE command_id IN ($1, $2)", cmdID, cmd2ID)
		_, _ = pool.Exec(cleanCtx, "DELETE FROM trips WHERE driver_id IN ($1, $2)", driverID, driver2ID)
	})

	validBody := marshalTestCommand(t, cmdID, userID, driverID, 55.75, 37.61, 55.76, 37.62, 1200)
	secondValidBody := marshalTestCommand(t, cmd2ID, uuid.New(), driver2ID, 55.77, 37.63, 55.78, 37.64, 750)

	// 1. кладём валидную команду, повтор с тем же command_id, битое сообщение и ещё одну валидную команду
	results := adminClient.ProduceSync(
		ctx,
		&kgo.Record{Topic: commandsTopic, Key: []byte(driverID.String()), Value: validBody},
		&kgo.Record{Topic: commandsTopic, Key: []byte(driverID.String()), Value: validBody},
		&kgo.Record{Topic: commandsTopic, Key: []byte(driver2ID.String()), Value: []byte(`{"broken":`)},
		&kgo.Record{Topic: commandsTopic, Key: []byte(driver2ID.String()), Value: secondValidBody},
	)
	require.NoError(t, results.FirstErr())

	// ждём появления обеих поездок в PostgreSQL
	require.Eventually(t, func() bool {
		ok1, err1 := repo.IsCommandProcessed(ctx, cmdID)
		ok2, err2 := repo.IsCommandProcessed(ctx, cmd2ID)
		return err1 == nil && err2 == nil && ok1 && ok2
	}, 20*time.Second, 200*time.Millisecond)

	// в trips по первому водителю должна быть ровно одна поездка
	var count int
	err = pool.QueryRow(ctx, "SELECT count(*) FROM trips WHERE driver_id = $1", driverID).Scan(&count)
	require.NoError(t, err)
	require.Equal(t, 1, count)

	// битое сообщение должно оказаться в DLQ с заполненными заголовками
	dlqReader, err := kgo.NewClient(
		kgo.SeedBrokers(brokers...),
		kgo.ConsumeTopics(dlqTopic),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()),
	)
	require.NoError(t, err)
	defer dlqReader.Close()

	var dlqRec *kgo.Record
	require.Eventually(t, func() bool {
		pollCtx, pollCancel := context.WithTimeout(ctx, 2*time.Second)
		defer pollCancel()
		fetches := dlqReader.PollFetches(pollCtx)
		fetches.EachRecord(func(r *kgo.Record) {
			dlqRec = r
		})
		return dlqRec != nil
	}, 15*time.Second, 200*time.Millisecond)

	carrier := &kafka.HeaderCarrier{Headers: &dlqRec.Headers}
	require.Equal(t, "invalid_payload", carrier.Get("dlq.reason"))
	require.Equal(t, commandsTopic, carrier.Get("dlq.original_topic"))
	require.Equal(t, []byte(`{"broken":`), dlqRec.Value)
}

func marshalTestCommand(
	t *testing.T,
	cmdID, userID, driverID uuid.UUID,
	startLat, startLng, endLat, endLng float64,
	price int64,
) []byte {
	t.Helper()

	type coords struct {
		Latitude  float64 `json:"latitude"`
		Longitude float64 `json:"longitude"`
	}
	payload := struct {
		CommandID  string `json:"command_id"`
		UserID     string `json:"user_id"`
		DriverID   string `json:"driver_id"`
		StartPoint coords `json:"start_point"`
		EndPoint   coords `json:"end_point"`
		Price      int64  `json:"price"`
		IssuedAt   string `json:"issued_at"`
	}{
		CommandID:  cmdID.String(),
		UserID:     userID.String(),
		DriverID:   driverID.String(),
		StartPoint: coords{Latitude: startLat, Longitude: startLng},
		EndPoint:   coords{Latitude: endLat, Longitude: endLng},
		Price:      price,
		IssuedAt:   time.Now().UTC().Format(time.RFC3339),
	}

	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	return raw
}
