package main

import (
	"context"
	"fmt"
	"github.com/zoiko/zoikonex/packages/platform/eventfeed"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"zoikonex/usage-ingestion-mediation/internal/delivery/kafka"
	"zoikonex/usage-ingestion-mediation/internal/repository/integration"
	carrierusageUC "zoikonex/usage-ingestion-mediation/internal/usecase/carrierusage"
	lineusageUC "zoikonex/usage-ingestion-mediation/internal/usecase/lineusage"

	"github.com/jackc/pgx/v5/pgxpool"
	googlegrpc "google.golang.org/grpc"

	"zoikonex/usage-ingestion-mediation/internal/config"
	grpcDelivery "zoikonex/usage-ingestion-mediation/internal/delivery/grpc"
	httpDelivery "zoikonex/usage-ingestion-mediation/internal/delivery/http"
	pgRepo "zoikonex/usage-ingestion-mediation/internal/repository/postgres"
	ingestionUC "zoikonex/usage-ingestion-mediation/internal/usecase/ingestion"
	ratingUC "zoikonex/usage-ingestion-mediation/internal/usecase/rating"
	suspenseUC "zoikonex/usage-ingestion-mediation/internal/usecase/suspense"

	outboxrelay "github.com/zoiko/zoikonex/packages/platform/outboxrelay"
	"zoikonex/usage-ingestion-mediation/internal/domain/outbox"

	"github.com/zoiko/zoikonex/packages/platform/healthcheck"
	"github.com/zoiko/zoikonex/packages/platform/telemetry"
	"time"
)

func main() {
	// Initialize OpenTelemetry (ZN-ADR-012)
	otelCtx, otelCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer otelCancel()
	shutdownTelemetry, err := telemetry.InitTracer(otelCtx, "usage-ingestion-mediation")
	if err != nil {
		slog.Error("failed to initialize OpenTelemetry", slog.String("error", err.Error()))
	} else {
		defer func() {
			shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer shutdownCancel()
			if err := shutdownTelemetry(shutdownCtx); err != nil {
				slog.Error("failed to shutdown OpenTelemetry", slog.String("error", err.Error()))
			}
		}()
	}

	// ─── Logger ──────────────────────────────────────────────────────────────
	logger := telemetry.SetupLogger("usage-ingestion-mediation")
	slog.SetDefault(logger)

	// ─── Config ──────────────────────────────────────────────────────────────
	cfg := config.Load()
	if err := cfg.Validate(); err != nil {
		logger.Error("invalid configuration", slog.String("error", err.Error()))
		os.Exit(1)
	}
	logger.Info("configuration loaded",
		slog.String("grpc_addr", cfg.GRPCAddr),
		slog.String("http_addr", cfg.HTTPAddr),
	)

	// ─── PostgreSQL ──────────────────────────────────────────────────────────
	pool, err := pgxpool.New(context.Background(), cfg.PostgresDSN)
	if err != nil {
		logger.Error("failed to create postgres pool", slog.String("error", err.Error()))
		os.Exit(1)
	}
	defer pool.Close()

	if err := pool.Ping(context.Background()); err != nil {
		logger.Error("postgres ping failed", slog.String("error", err.Error()))
		os.Exit(1)
	}
	logger.Info("postgres connected")

	// ─── Repositories ────────────────────────────────────────────────────────
	txMgr := pgRepo.NewTxManager(pool)
	outboxRepo := pgRepo.NewOutboxRepository(pool)
	rawRepo := pgRepo.NewRawRecordRepository(pool)
	normRepo := pgRepo.NewNormalisedRepository(pool)
	suspRepo := pgRepo.NewSuspenseRepository(pool)
	ratingRepo := pgRepo.NewRatingRepository(pool)

	// ─── Idempotency Store ───────────────────────────────────────────────────
	idempotencyRepo := pgRepo.NewIdempotencyRepository(pool)

	// ─── Use Cases ───────────────────────────────────────────────────────────
	ingestUsecase := ingestionUC.New(rawRepo, normRepo, suspRepo, outboxRepo, txMgr)
	rateUsecase := ratingUC.New(normRepo, ratingRepo, outboxRepo, txMgr)
	suspUsecase := suspenseUC.New(suspRepo, txMgr)

	// ─── JWT Verifier ─────────────────────────────────────────────────────────
	jwtVerifier, err := httpDelivery.NewJWTVerifier(cfg.IdentityJWKSURL)
	if err != nil {
		logger.Error("failed to initialize JWT verifier", slog.String("error", err.Error()))
		os.Exit(1)
	}

	// ─── HTTP REST Gateway ───────────────────────────────────────────────────

	// ─── Shared Health Check ──────────────────────────────────────────────────
	healthHandler := healthcheck.New("usage-ingestion-mediation").
		AddCheck("postgres", healthcheck.Hard, func(ctx context.Context) error {
			return pool.Ping(ctx)
		})

	if len(cfg.KafkaBrokers) > 0 {
		healthHandler.AddCheck("kafka", healthcheck.Soft, func(ctx context.Context) error {
			var dialer net.Dialer
			for _, b := range cfg.KafkaBrokers {
				if b == "" {
					continue
				}
				conn, err := dialer.DialContext(ctx, "tcp", b)
				if err == nil {
					conn.Close()
					return nil
				}
			}
			return fmt.Errorf("failed to connect to any kafka broker")
		})
	}

	// Carrier usage (MVNO-C business flows, section 6), read through
	// integration-ecosystem's provider gateway with the caller's token.
	var carrierUsecase carrierusageUC.Usecase
	if cfg.IntegrationURL != "" {
		carrierUsecase = carrierusageUC.New(integration.NewUsageGateway(cfg.IntegrationURL, nil),
			pgRepo.NewCarrierUsageRepository(pool), outboxRepo, txMgr)
	} else {
		logger.Warn("carrier usage DISABLED: set INTEGRATION_URL")
	}
	lineUsage := &lineusageUC.Usecase{Repo: pgRepo.NewLineUsageRepository(pool), Tx: txMgr, Logger: logger}
	httpServer := httpDelivery.NewServer(cfg, logger, pool, ingestUsecase, rateUsecase, suspUsecase, carrierUsecase, lineUsage, jwtVerifier, idempotencyRepo, healthHandler)

	// ─── gRPC Server ─────────────────────────────────────────────────────────
	interceptorChain := grpcDelivery.ChainUnaryInterceptors(
		grpcDelivery.RecoveryInterceptor(logger),
		grpcDelivery.LoggingInterceptor(logger),
		grpcDelivery.TenantInterceptor(),
	)

	grpcServer := googlegrpc.NewServer(
		googlegrpc.UnaryInterceptor(interceptorChain),
	)

	// NOTE: gRPC service registration will be added when proto definitions
	// are generated. The gRPC server is wired and ready.
	_ = grpcServer

	// ─── Outbox Relay ─────────────────────────────────────────────────────────
	relayAdapter := &outboxRelayAdapter{repo: outboxRepo, pool: pool}
	relay := outboxrelay.New(relayAdapter, cfg.KafkaBrokers, nil, logger)
	relay.SetPollInterval(cfg.OutboxPollInterval)
	relay.SetBatchSize(cfg.OutboxBatchSize)

	outboxCtx, cancelOutbox := context.WithCancel(context.Background())
	defer cancelOutbox()
	go relay.Start(outboxCtx)
	if len(cfg.KafkaBrokers) > 0 {
		go eventfeed.Run(outboxCtx, cfg.KafkaBrokers, kafka.LineUsage(lineUsage), logger)
	}

	// ─── Net Listener ─────────────────────────────────────────────────────────
	lis, err := net.Listen("tcp", cfg.GRPCAddr)
	if err != nil {
		logger.Error("failed to open TCP listener",
			slog.String("addr", cfg.GRPCAddr),
			slog.String("error", err.Error()),
		)
		os.Exit(1)
	}

	// ─── Start + Graceful Shutdown ────────────────────────────────────────────
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		logger.Info(fmt.Sprintf("gRPC server listening on %s", cfg.GRPCAddr))
		if err := grpcServer.Serve(lis); err != nil {
			logger.Error("gRPC server terminated with error", slog.String("error", err.Error()))
		}
	}()

	go func() {
		if err := httpServer.Start(); err != nil && err != http.ErrServerClosed {
			logger.Error("REST HTTP Gateway terminated with error", slog.String("error", err.Error()))
		}
	}()

	sig := <-quit
	logger.Info("shutdown signal received", slog.String("signal", sig.String()))

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.GracefulShutdownTimeout)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		logger.Error("REST HTTP Gateway shutdown error", slog.String("error", err.Error()))
	}
	logger.Info("REST HTTP Gateway stopped gracefully")

	grpcServer.GracefulStop()
	logger.Info("gRPC server stopped gracefully")
}

// outboxRelayAdapter adapts the service's outbox repository to the platform outbox relay.
type outboxRelayAdapter struct {
	repo outbox.Repository
	pool *pgxpool.Pool
}

func (a *outboxRelayAdapter) GetPending(ctx context.Context, limit int) ([]outboxrelay.OutboxMessage, error) {
	msgs, err := a.repo.GetPending(ctx, limit)
	if err != nil {
		return nil, err
	}
	res := make([]outboxrelay.OutboxMessage, len(msgs))
	for i, m := range msgs {
		res[i] = outboxrelay.OutboxMessage{
			ID:            m.ID,
			AggregateType: m.AggregateType,
			AggregateID:   m.AggregateID,
			EventType:     m.EventType,
			PayloadJSON:   m.PayloadJSON,
		}
	}
	return res, nil
}

func (a *outboxRelayAdapter) MarkProcessed(ctx context.Context, id string) error {
	return a.repo.MarkProcessed(ctx, id)
}

func (a *outboxRelayAdapter) MarkFailed(ctx context.Context, id string, reason string) error {
	_, err := a.pool.Exec(ctx, `UPDATE usage.outbox SET status = 'FAILED' WHERE id = $1::uuid`, id)
	return err
}
