package container

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc"

	"github.com/KirillKrainov22/tripgo/internal/config"
	"github.com/KirillKrainov22/tripgo/internal/consumer/tripcommands"
	"github.com/KirillKrainov22/tripgo/internal/gateway/events"
	"github.com/KirillKrainov22/tripgo/internal/gateway/push"
	grpcserver "github.com/KirillKrainov22/tripgo/internal/grpc/server"
	grpcadd "github.com/KirillKrainov22/tripgo/internal/grpc/trip/addposition"
	grpccreate "github.com/KirillKrainov22/tripgo/internal/grpc/trip/create"
	grpcfinish "github.com/KirillKrainov22/tripgo/internal/grpc/trip/finish"
	grpcget "github.com/KirillKrainov22/tripgo/internal/grpc/trip/get"
	grpclist "github.com/KirillKrainov22/tripgo/internal/grpc/trip/listpositions"
	positionlisthttp "github.com/KirillKrainov22/tripgo/internal/http/position/list"
	positionsavehttp "github.com/KirillKrainov22/tripgo/internal/http/position/save"
	"github.com/KirillKrainov22/tripgo/internal/http/router"
	tripcreatehttp "github.com/KirillKrainov22/tripgo/internal/http/trip/create"
	tripfinishhttp "github.com/KirillKrainov22/tripgo/internal/http/trip/finish"
	tripgethttp "github.com/KirillKrainov22/tripgo/internal/http/trip/get"
	"github.com/KirillKrainov22/tripgo/internal/infra/kafka"
	"github.com/KirillKrainov22/tripgo/internal/infra/postgres"
	"github.com/KirillKrainov22/tripgo/internal/infra/postgres/transaction"
	"github.com/KirillKrainov22/tripgo/internal/infra/telemetry"
	commandrepo "github.com/KirillKrainov22/tripgo/internal/repository/command"
	idempotencyrepo "github.com/KirillKrainov22/tripgo/internal/repository/idempotency"
	positionrepo "github.com/KirillKrainov22/tripgo/internal/repository/position"
	triprepo "github.com/KirillKrainov22/tripgo/internal/repository/trip"
	positionlist "github.com/KirillKrainov22/tripgo/internal/usecase/position/list"
	positionsave "github.com/KirillKrainov22/tripgo/internal/usecase/position/save"
	commanduc "github.com/KirillKrainov22/tripgo/internal/usecase/trip/command"
	"github.com/KirillKrainov22/tripgo/internal/usecase/trip/create"
	"github.com/KirillKrainov22/tripgo/internal/usecase/trip/finish"
	"github.com/KirillKrainov22/tripgo/internal/usecase/trip/get"
	idempotencyworker "github.com/KirillKrainov22/tripgo/internal/worker/idempotency"
	"github.com/KirillKrainov22/tripgo/internal/worker/positions"
)

type positionGateway interface {
	RequestPosition(context.Context, uuid.UUID, uuid.UUID) error
	Close()
}

type App struct {
	producer       *kafka.Producer
	consumer       *kafka.Consumer
	logger         *slog.Logger
	telemetry      *telemetry.Telemetry
	pool           *pgxpool.Pool
	listener       net.Listener
	server         *http.Server
	cancelRequests context.CancelFunc
	cleaner        *idempotencyworker.Cleaner
	poller         *positions.Pool
	push           positionGateway
	grpcServer     *grpc.Server
	grpcListener   net.Listener
	backgroundCtx  context.Context
	stopBackground context.CancelFunc
	backgroundDone chan struct{}
}

func New(ctx context.Context, cfg config.Config) (*App, error) {
	logger := telemetry.NewLogger(os.Stdout, cfg.LogLevel)
	tel, err := telemetry.Setup(ctx, logger)
	if err != nil {
		return nil, fmt.Errorf("setup telemetry: %w", err)
	}
	meter := tel.Meter()

	pool, err := postgres.NewPool(ctx, postgres.Config{
		URL:             cfg.DatabaseURL,
		MaxConns:        cfg.DatabaseMaxConns,
		MinConns:        cfg.DatabaseMinConns,
		MaxConnLifetime: cfg.DatabaseMaxConnLifetime,
		ConnectTimeout:  cfg.DatabaseConnectTimeout,
	}, tel.TracerProvider, meter)
	if err != nil {
		return nil, errors.Join(err, tel.Shutdown(ctx))
	}

	app, err := build(ctx, cfg, logger, tel, pool)
	if err != nil {
		shutdownErr := tel.Shutdown(ctx)
		pool.Close()
		return nil, errors.Join(err, shutdownErr)
	}
	return app, nil
}

func build(ctx context.Context, cfg config.Config, logger *slog.Logger, tel *telemetry.Telemetry, pool *pgxpool.Pool) (*App, error) {
	meter := tel.Meter()
	trips := triprepo.New(pool, cfg.DatabaseQueryTimeout)
	keys := idempotencyrepo.New(pool, cfg.DatabaseQueryTimeout)
	positionStore := positionrepo.New(pool, cfg.DatabaseQueryTimeout)
	txManager := transaction.NewManager(pool, cfg.DatabaseTxTimeout)
	var pushClient positionGateway
	var err error
	switch cfg.PushTransport {
	case "grpc":
		pushClient, err = push.NewGRPC(cfg.PushGRPCAddr, cfg.PushRequestTimeout, logger, meter, tel.TracerProvider)
	case "http":
		pushClient = push.New(cfg.PushHTTPURL, cfg.PushRequestTimeout, tel.TracerProvider)
	default:
		return nil, fmt.Errorf("unsupported PUSH_TRANSPORT %q", cfg.PushTransport)
	}
	if err != nil {
		return nil, err
	}
	built := false
	defer func() {
		if !built {
			pushClient.Close()
		}
	}()

	tripMetrics, err := telemetry.NewTripMetrics(meter)
	if err != nil {
		return nil, err
	}
	if err := telemetry.RegisterActiveTrips(meter, trips.CountActive); err != nil {
		return nil, err
	}
	poller, err := positions.New(positions.Config{
		CheckInterval:  cfg.PositionCheckInterval,
		StaleAfter:     cfg.PositionStaleAfter,
		Workers:        cfg.PositionWorkers,
		QueueSize:      cfg.PositionQueueSize,
		BatchSize:      cfg.PositionScanBatchSize,
		RequestTimeout: cfg.PushRequestTimeout,
	}, trips, pushClient, positions.NewTicker, meter, tel.TracerProvider, logger)
	if err != nil {
		return nil, err
	}

	createUC := create.New(trips, keys, txManager, tripMetrics, logger, cfg.IdempotencyTTL)
	getUC := get.New(trips)
	producer, err := kafka.NewProducer(cfg.Brokers, cfg.BrokerTimeout, meter, tel.TracerProvider, kafka.LoopbackDialer(cfg.BrokerLoopbackHost, cfg.BrokerTimeout))
	if err != nil {
		return nil, err
	}
	defer func() {
		if !built {
			producer.Close()
		}
	}()
	eventMetrics, err := telemetry.NewEventMetrics(meter)
	if err != nil {
		return nil, err
	}
	commands := commanduc.New(commandrepo.New(pool, cfg.DatabaseQueryTimeout), txManager, createUC, tripMetrics, logger)
	consumer, err := kafka.NewConsumer(cfg.Brokers, cfg.CommandsTopic, cfg.ConsumerGroup, cfg.ConsumerWorkers, cfg.BrokerTimeout, cfg.BrokerReconnectInterval, tripcommands.New(commands, producer, cfg.DLQTopic, eventMetrics, logger, tel.TracerProvider), meter, logger, kafka.LoopbackDialer(cfg.BrokerLoopbackHost, cfg.BrokerTimeout))
	if err != nil {
		return nil, err
	}
	defer func() {
		if !built {
			consumer.Close()
		}
	}()
	finishUC := finish.New(trips, txManager, tripMetrics, logger).WithEvents(events.New(producer, cfg.EventsTopic), eventMetrics)
	saveUC := positionsave.New(trips, positionStore, txManager, poller, tripMetrics)
	listUC := positionlist.New(trips, positionStore)
	grpcServer, err := grpcserver.New(grpcserver.Handlers{Create: grpccreate.New(createUC).Handle, Get: grpcget.New(getUC).Handle, Finish: grpcfinish.New(finishUC).Handle, AddPosition: grpcadd.New(saveUC).Handle, ListPositions: grpclist.New(listUC).Handle}, logger, meter, tel.TracerProvider)
	if err != nil {
		return nil, err
	}
	handler, err := router.New(router.Config{
		CreateTrip:     tripcreatehttp.New(createUC, logger),
		GetTrip:        tripgethttp.New(getUC, logger),
		FinishTrip:     tripfinishhttp.New(finishUC, logger),
		SavePosition:   positionsavehttp.New(saveUC, logger),
		ListPositions:  positionlisthttp.New(listUC, logger),
		Ping:           pool.Ping,
		ReadyTimeout:   cfg.DatabaseQueryTimeout,
		Logger:         logger,
		TracerProvider: tel.TracerProvider,
		Meter:          meter,
	})
	if err != nil {
		return nil, err
	}

	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.HTTPAddr)
	if err != nil {
		return nil, fmt.Errorf("listen on HTTP_ADDR: %w", err)
	}

	grpcListener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.GRPCAddr)
	if err != nil {
		_ = listener.Close()
		return nil, fmt.Errorf("listen on GRPC_ADDR: %w", err)
	}
	built = true
	requestCtx, cancelRequests := context.WithCancel(context.WithoutCancel(ctx))
	backgroundCtx, stopBackground := context.WithCancel(context.WithoutCancel(ctx))
	server := &http.Server{
		Handler:           handler,
		ReadTimeout:       cfg.HTTPReadTimeout,
		ReadHeaderTimeout: cfg.HTTPReadHeaderTimeout,
		WriteTimeout:      cfg.HTTPWriteTimeout,
		IdleTimeout:       cfg.HTTPIdleTimeout,
		BaseContext:       func(net.Listener) context.Context { return requestCtx },
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelError),
	}
	return &App{
		producer: producer, consumer: consumer,
		grpcServer: grpcServer, grpcListener: grpcListener,
		logger:         logger,
		telemetry:      tel,
		pool:           pool,
		listener:       listener,
		server:         server,
		cancelRequests: cancelRequests,
		cleaner:        idempotencyworker.NewCleaner(keys, cfg.IdempotencyCleanupInterval, logger),
		poller:         poller,
		push:           pushClient,
		backgroundCtx:  backgroundCtx,
		stopBackground: stopBackground,
		backgroundDone: make(chan struct{}),
	}, nil
}

func (a *App) Logger() *slog.Logger {
	return a.logger
}

func (a *App) Start() <-chan error {
	go func() {
		defer close(a.backgroundDone)
		a.cleaner.Run(a.backgroundCtx)
	}()
	a.poller.Start(context.WithoutCancel(a.backgroundCtx))
	serveErrors := make(chan error, 3)
	go func() {
		err := a.server.Serve(a.listener)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		serveErrors <- err
	}()
	go func() {
		err := a.grpcServer.Serve(a.grpcListener)
		if errors.Is(err, grpc.ErrServerStopped) {
			err = nil
		}
		serveErrors <- err
	}()
	a.logger.Info("gRPC server started", "address", a.grpcListener.Addr().String())
	consumerErrors := a.consumer.Start(context.WithoutCancel(a.backgroundCtx))
	go func() {
		err := <-consumerErrors
		if err != nil {
			serveErrors <- err
		}
	}()
	a.logger.Info("HTTP server started", "address", a.listener.Addr().String())
	return serveErrors
}

func (a *App) Shutdown(ctx context.Context) error {
	var errs []error
	grpcDone := make(chan struct{})
	go func() { a.grpcServer.GracefulStop(); close(grpcDone) }()
	if err := a.server.Shutdown(ctx); err != nil {
		a.cancelRequests()
		_ = a.server.Close()
		errs = append(errs, fmt.Errorf("HTTP shutdown: %w", err))
	}

	if err := wait(ctx, grpcDone); err != nil {
		errs = append(errs, fmt.Errorf("gRPC shutdown: %w", err))
		a.grpcServer.Stop()
	}
	a.stopBackground()
	a.poller.StopScanner()
	if err := wait(ctx, a.backgroundDone); err != nil {
		errs = append(errs, fmt.Errorf("stop background workers: %w", err))
	}
	if err := a.poller.StopWorkers(ctx); err != nil {
		errs = append(errs, err)
	}
	if err := a.consumer.Stop(ctx); err != nil {
		errs = append(errs, err)
	}
	a.producer.Close()
	a.push.Close()

	if err := a.telemetry.Shutdown(ctx); err != nil {
		a.logger.Warn("telemetry shutdown failed", "error", err)
	}

	poolClosed := make(chan struct{})
	go func() {
		a.pool.Close()
		close(poolClosed)
	}()
	if err := wait(ctx, poolClosed); err != nil {
		errs = append(errs, fmt.Errorf("close database pool: %w", err))
	}
	return errors.Join(errs...)
}

func wait(ctx context.Context, done <-chan struct{}) error {
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("shutdown exceeded SHUTDOWN_TIMEOUT: %w", ctx.Err())
	}
}
