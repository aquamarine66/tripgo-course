package container

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"

	"github.com/aquamarine66/tripgo-course/internal/config"
	"github.com/aquamarine66/tripgo-course/internal/consumer/tripcommands"
	"github.com/aquamarine66/tripgo-course/internal/gateway/push"
	grpcserver "github.com/aquamarine66/tripgo-course/internal/grpc"
	grpcaddpos "github.com/aquamarine66/tripgo-course/internal/grpc/trip/addposition"
	grpccreate "github.com/aquamarine66/tripgo-course/internal/grpc/trip/create"
	grpcfinish "github.com/aquamarine66/tripgo-course/internal/grpc/trip/finish"
	grpcget "github.com/aquamarine66/tripgo-course/internal/grpc/trip/get"
	grpclistpos "github.com/aquamarine66/tripgo-course/internal/grpc/trip/listpositions"
	grpcwatch "github.com/aquamarine66/tripgo-course/internal/grpc/trip/watchpositions"
	httpserver "github.com/aquamarine66/tripgo-course/internal/http"
	addposhandler "github.com/aquamarine66/tripgo-course/internal/http/trip/addposition"
	createhandler "github.com/aquamarine66/tripgo-course/internal/http/trip/create"
	finishhandler "github.com/aquamarine66/tripgo-course/internal/http/trip/finish"
	gethandler "github.com/aquamarine66/tripgo-course/internal/http/trip/get"
	listposhandler "github.com/aquamarine66/tripgo-course/internal/http/trip/listpositions"
	"github.com/aquamarine66/tripgo-course/internal/infra/kafka"
	"github.com/aquamarine66/tripgo-course/internal/infra/postgres"
	"github.com/aquamarine66/tripgo-course/internal/infra/postgres/transaction"
	"github.com/aquamarine66/tripgo-course/internal/infra/telemetry"
	triprepo "github.com/aquamarine66/tripgo-course/internal/repository/trip"
	posstream "github.com/aquamarine66/tripgo-course/internal/stream/positions"
	addposuc "github.com/aquamarine66/tripgo-course/internal/usecase/trip/addposition"
	createuc "github.com/aquamarine66/tripgo-course/internal/usecase/trip/create"
	createcmduc "github.com/aquamarine66/tripgo-course/internal/usecase/trip/createfromcommand"
	finishuc "github.com/aquamarine66/tripgo-course/internal/usecase/trip/finish"
	getuc "github.com/aquamarine66/tripgo-course/internal/usecase/trip/get"
	listposuc "github.com/aquamarine66/tripgo-course/internal/usecase/trip/listpositions"
	"github.com/aquamarine66/tripgo-course/internal/worker/positions"
)

const (
	defaultStreamBufferSize = 16
	telemetryFlushBudget    = 2 * time.Second
)

// собирает и держит все зависимости сервиса в одном месте
type Container struct {
	cfg           *config.Config
	logger        *slog.Logger
	providers     *telemetry.Providers
	pool          *pgxpool.Pool
	pushClient    *push.Client
	kafkaProducer *kafka.Producer
	kafkaConsumer *kafka.Consumer
	posPool       *positions.Pool
	posHub        *posstream.Hub
	httpSrv       *http.Server
	grpcSrv       *grpc.Server
	healthSrv     *health.Server
}

// поднимаем телеметрию, бд, брокер, гейтвей пушей, воркеры, юзкейсы и оба транспорта (http + grpc)
func New(ctx context.Context, cfg *config.Config) (*Container, error) {
	logger := telemetry.NewLogger(cfg.OTelServiceName, cfg.LogLevel)

	providers, err := telemetry.Setup(ctx, telemetry.Config{
		ServiceName:      cfg.OTelServiceName,
		ServiceVersion:   cfg.OTelServiceVersion,
		ServiceNamespace: cfg.OTelServiceNamespace,
		Environment:      cfg.OTelEnvironment,
		OTLPEndpoint:     cfg.OTelExporterEndpoint,
		OTLPProtocol:     cfg.OTelExporterProtocol,
		TracesSampler:    cfg.OTelTracesSampler,
		TracesSamplerArg: cfg.OTelTracesSamplerArg,
	})
	if err != nil {
		return nil, fmt.Errorf("setup telemetry: %w", err)
	}

	poolTracer := postgres.NewTracer(providers.TracerProvider, providers.MeterProvider)

	pool, err := postgres.NewPool(ctx, postgres.Config{
		DSN:             cfg.DatabaseURL,
		MaxConns:        cfg.DBMaxConns,
		MinConns:        cfg.DBMinConns,
		MaxConnLifetime: cfg.DBMaxConnLifetime,
		ConnectTimeout:  cfg.DBConnectTimeout,
	}, poolTracer)
	if err != nil {
		_ = providers.Shutdown(ctx)
		return nil, fmt.Errorf("init postgres pool: %w", err)
	}

	var cleanups []func()
	cleanups = append(cleanups, func() {
		pool.Close()
		_ = providers.Shutdown(ctx)
	})
	runCleanup := func() {
		for i := len(cleanups) - 1; i >= 0; i-- {
			cleanups[i]()
		}
	}

	txManager := transaction.NewManager(pool)
	repo := triprepo.New(pool, cfg.DBQueryTimeout)

	metrics, err := telemetry.NewMetrics(providers.Meter)
	if err != nil {
		runCleanup()
		return nil, fmt.Errorf("init metrics: %w", err)
	}

	pushClient, err := push.New(push.Config{
		Target:         cfg.PushGRPCAddr,
		Timeout:        cfg.PushRequestTimeout,
		TracerProvider: providers.TracerProvider,
		Propagator:     providers.Propagator,
		Metrics:        metrics,
	})
	if err != nil {
		runCleanup()
		return nil, fmt.Errorf("init push gateway: %w", err)
	}
	cleanups = append(cleanups, func() {
		_ = pushClient.Close()
	})

	posPool, err := positions.New(positions.Config{
		CheckInterval:      cfg.PositionCheckInterval,
		StaleAfter:         cfg.PositionStaleAfter,
		Workers:            cfg.PositionWorkers,
		QueueSize:          cfg.PositionQueueSize,
		PushRequestTimeout: cfg.PushRequestTimeout,
	}, repo, pushClient, metrics, providers.Tracer, logger)
	if err != nil {
		runCleanup()
		return nil, fmt.Errorf("init positions worker pool: %w", err)
	}

	kafkaProducer, err := kafka.NewProducer(kafka.ProducerConfig{
		Brokers:     cfg.BrokerBrokers,
		EventsTopic: cfg.TripEventsTopic,
		DLQTopic:    cfg.TripCommandsDLQTopic,
		Tracer:      providers.Tracer,
		Propagator:  providers.Propagator,
		Metrics:     metrics,
		Logger:      logger,
	})
	if err != nil {
		runCleanup()
		return nil, fmt.Errorf("init kafka producer: %w", err)
	}
	cleanups = append(cleanups, kafkaProducer.Close)

	posHub := posstream.NewHub(defaultStreamBufferSize)

	createUseCase := createuc.New(repo, txManager, metrics, logger)
	getUseCase := getuc.New(repo)
	finishUseCase := finishuc.New(
		repo,
		txManager,
		metrics,
		logger,
		finishuc.WithEventPublisher(kafkaProducer),
		finishuc.WithStreamCloser(posHub),
	)
	addPosUseCase := addposuc.New(
		repo,
		txManager,
		posPool,
		metrics,
		addposuc.WithBroadcaster(posHub),
	)
	listPosUseCase := listposuc.New(repo)
	createCmdUseCase := createcmduc.New(repo, createUseCase, txManager)

	cmdHandler := tripcommands.New(
		createCmdUseCase,
		kafkaProducer,
		metrics,
		providers.Tracer,
		providers.Propagator,
		logger,
	)
	kafkaConsumer, err := kafka.NewConsumer(kafka.ConsumerConfig{
		Brokers: cfg.BrokerBrokers,
		Topic:   cfg.TripCommandsTopic,
		Group:   cfg.ConsumerGroup,
		Handler: cmdHandler,
		Metrics: metrics,
		Logger:  logger,
	})
	if err != nil {
		runCleanup()
		return nil, fmt.Errorf("init kafka consumer: %w", err)
	}

	createHTTP, err := createhandler.New(createUseCase, logger)
	if err != nil {
		runCleanup()
		return nil, fmt.Errorf("init create trip handler: %w", err)
	}
	addPosHTTP, err := addposhandler.New(addPosUseCase, logger)
	if err != nil {
		runCleanup()
		return nil, fmt.Errorf("init add position handler: %w", err)
	}
	getHTTP := gethandler.New(getUseCase, logger)
	finishHTTP := finishhandler.New(finishUseCase, logger)
	listPosHTTP := listposhandler.New(listPosUseCase, logger)

	router := httpserver.NewRouter(httpserver.RouterConfig{
		Create:          createHTTP,
		Get:             getHTTP,
		Finish:          finishHTTP,
		AddPosition:     addPosHTTP,
		ListPositions:   listPosHTTP,
		DB:              pool,
		ReadyTimeout:    cfg.DBQueryTimeout,
		Logger:          logger,
		TracerProvider:  providers.TracerProvider,
		Propagator:      providers.Propagator,
		RequestDuration: metrics.HTTPRequestDuration,
		ActiveRequests:  metrics.HTTPActiveRequests,
	})

	httpSrv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           router,
		ReadTimeout:       cfg.HTTPReadTimeout,
		ReadHeaderTimeout: cfg.HTTPReadHeaderTimeout,
		WriteTimeout:      cfg.HTTPWriteTimeout,
		IdleTimeout:       cfg.HTTPIdleTimeout,
	}

	grpcSrv, healthSrv := grpcserver.New(grpcserver.Config{
		TracerProvider:        providers.TracerProvider,
		Propagator:            providers.Propagator,
		Metrics:               metrics,
		Logger:                logger,
		CreateHandler:         grpccreate.New(createUseCase, logger),
		GetHandler:            grpcget.New(getUseCase, logger),
		FinishHandler:         grpcfinish.New(finishUseCase, logger),
		AddPositionHandler:    grpcaddpos.New(addPosUseCase, logger),
		ListPositionsHandler:  grpclistpos.New(listPosUseCase, logger),
		WatchPositionsHandler: grpcwatch.New(getUseCase, posHub, logger),
	})

	return &Container{
		cfg:           cfg,
		logger:        logger,
		providers:     providers,
		pool:          pool,
		pushClient:    pushClient,
		kafkaProducer: kafkaProducer,
		kafkaConsumer: kafkaConsumer,
		posPool:       posPool,
		posHub:        posHub,
		httpSrv:       httpSrv,
		grpcSrv:       grpcSrv,
		healthSrv:     healthSrv,
	}, nil
}

// отдаём настроенный логгер сервиса
func (c *Container) Logger() *slog.Logger {
	return c.logger
}

// запускаем http, grpc, kafka-консьюмер и пул воркеров, а при остановке аккуратно гасим всё по порядку
func (c *Container) Run(ctx context.Context) error {
	baseCtx := context.WithoutCancel(ctx)

	grpcLis, err := net.Listen("tcp", c.cfg.GRPCAddr)
	if err != nil {
		return fmt.Errorf("listen grpc %s: %w", c.cfg.GRPCAddr, err)
	}

	consumerCtx, cancelConsumer := context.WithCancel(baseCtx)
	consumerDone := make(chan error, 1)
	go func() {
		c.logger.InfoContext(baseCtx, "kafka consumer started",
			"topic", c.cfg.TripCommandsTopic,
			"group", c.cfg.ConsumerGroup,
		)
		consumerDone <- c.kafkaConsumer.Run(consumerCtx)
	}()

	// передаём контекст без автоотмены, чтобы сканер остановился строго после транспортов
	c.posPool.Start(baseCtx)

	serverErrors := make(chan error, 2)
	go func() {
		c.logger.InfoContext(baseCtx, "http server started", "addr", c.cfg.HTTPAddr)
		if serveErr := c.httpSrv.ListenAndServe(); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			serverErrors <- fmt.Errorf("http server failed: %w", serveErr)
			return
		}
		serverErrors <- nil
	}()

	go func() {
		c.logger.InfoContext(baseCtx, "grpc server started", "addr", c.cfg.GRPCAddr)
		if serveErr := c.grpcSrv.Serve(grpcLis); serveErr != nil && !errors.Is(serveErr, grpc.ErrServerStopped) {
			serverErrors <- fmt.Errorf("grpc server failed: %w", serveErr)
			return
		}
		serverErrors <- nil
	}()

	var runErr error
	select {
	case srvErr := <-serverErrors:
		if srvErr != nil {
			runErr = srvErr
		}
	case <-ctx.Done():
		c.logger.InfoContext(baseCtx, "shutdown signal received, stopping gracefully")
	}

	shutdownCtx, cancel := context.WithTimeout(baseCtx, c.cfg.ShutdownTimeout)
	defer cancel()

	// 1. закрываем активные стримы координат и перестаём принимать новые http и grpc-запросы
	c.healthSrv.Shutdown()
	c.posHub.Close()

	if err := c.httpSrv.Shutdown(shutdownCtx); err != nil {
		c.logger.ErrorContext(shutdownCtx, "http server shutdown timed out, forcing close", "error", err)
		runErr = errors.Join(runErr, err, c.httpSrv.Close())
	}
	if err := c.stopGRPC(shutdownCtx); err != nil {
		c.logger.ErrorContext(shutdownCtx, "grpc server shutdown timed out, forcing stop", "error", err)
		runErr = errors.Join(runErr, err)
	}

	// 2. останавливаем консьюмер, дожидаясь доработки текущего сообщения
	cancelConsumer()
	if err := <-consumerDone; err != nil {
		c.logger.ErrorContext(shutdownCtx, "kafka consumer stopped with error", "error", err)
		runErr = errors.Join(runErr, err)
	}

	// 3. останавливаем сканер и даём воркерам доработать оставшиеся в очереди задачи
	c.posPool.StopScanner()
	if err := c.posPool.WaitWorkers(shutdownCtx); err != nil {
		runErr = errors.Join(runErr, err)
	}

	// 4. закрываем исходящий grpc-клиент пушей и кафка-продьюсер
	if err := c.pushClient.Close(); err != nil {
		c.logger.ErrorContext(shutdownCtx, "push client close failed", "error", err)
		runErr = errors.Join(runErr, err)
	}
	c.kafkaProducer.Close()

	// 5. сбрасываем телеметрию в рамках отдельного бюджета времени
	flushCtx, flushCancel := context.WithTimeout(baseCtx, telemetryFlushBudget)
	defer flushCancel()
	if err := c.providers.Shutdown(flushCtx); err != nil {
		c.logger.ErrorContext(flushCtx, "telemetry shutdown failed", "error", err)
		runErr = errors.Join(runErr, err)
	}

	c.pool.Close()
	c.logger.InfoContext(baseCtx, "service stopped")
	return runErr
}

func (c *Container) stopGRPC(ctx context.Context) error {
	stopped := make(chan struct{})
	go func() {
		c.grpcSrv.GracefulStop()
		close(stopped)
	}()

	select {
	case <-stopped:
		return nil
	case <-ctx.Done():
		c.grpcSrv.Stop()
		<-stopped
		return ctx.Err()
	}
}
