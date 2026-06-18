package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	googlegrpc "google.golang.org/grpc"

	"zoikonex/usage-ingestion-mediation/internal/config"
	grpcDelivery "zoikonex/usage-ingestion-mediation/internal/delivery/grpc"
	httpDelivery "zoikonex/usage-ingestion-mediation/internal/delivery/http"
	pgRepo "zoikonex/usage-ingestion-mediation/internal/repository/postgres"
	ingestionUC "zoikonex/usage-ingestion-mediation/internal/usecase/ingestion"
	ratingUC "zoikonex/usage-ingestion-mediation/internal/usecase/rating"
	suspenseUC "zoikonex/usage-ingestion-mediation/internal/usecase/suspense"
)

func main() {
	// ─── Logger ──────────────────────────────────────────────────────────────
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
	slog.SetDefault(logger)

	// ─── Config ──────────────────────────────────────────────────────────────
	cfg := config.Load()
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
	txMgr      := pgRepo.NewTxManager(pool)
	outboxRepo := pgRepo.NewOutboxRepository(pool)
	rawRepo    := pgRepo.NewRawRecordRepository(pool)
	normRepo   := pgRepo.NewNormalisedRepository(pool)
	suspRepo   := pgRepo.NewSuspenseRepository(pool)
	ratingRepo := pgRepo.NewRatingRepository(pool)

	// ─── Idempotency Store ───────────────────────────────────────────────────
	idempotencyRepo := pgRepo.NewIdempotencyRepository(pool)

	// ─── Use Cases ───────────────────────────────────────────────────────────
	ingestUsecase := ingestionUC.New(rawRepo, normRepo, suspRepo, outboxRepo, txMgr)
	rateUsecase   := ratingUC.New(normRepo, ratingRepo, outboxRepo, txMgr)
	suspUsecase   := suspenseUC.New(suspRepo, txMgr)

	// ─── JWT Verifier ─────────────────────────────────────────────────────────
	jwtVerifier, err := httpDelivery.NewJWTVerifier(cfg.IdentityJWKSURL)
	if err != nil {
		logger.Error("failed to initialize JWT verifier", slog.String("error", err.Error()))
		os.Exit(1)
	}

	// ─── HTTP REST Gateway ───────────────────────────────────────────────────
	httpServer := httpDelivery.NewServer(cfg, logger, pool, ingestUsecase, rateUsecase, suspUsecase, jwtVerifier, idempotencyRepo)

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
	outboxCtx, cancelOutbox := context.WithCancel(context.Background())
	defer cancelOutbox()
	go func() {
		logger.Info("outbox relay started", slog.Duration("poll_interval", cfg.OutboxPollInterval))
		ticker := time.NewTicker(cfg.OutboxPollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-outboxCtx.Done():
				logger.Info("outbox relay stopped")
				return
			case <-ticker.C:
				pending, err := outboxRepo.GetPending(outboxCtx, cfg.OutboxBatchSize)
				if err != nil {
					logger.Error("outbox relay: get pending failed", slog.String("error", err.Error()))
					continue
				}
				for _, msg := range pending {
					logger.Info("outbox relay: publishing event",
						slog.String("id", msg.ID),
						slog.String("event_type", msg.EventType),
						slog.String("aggregate_type", msg.AggregateType),
					)
					// TODO: publish to Kafka when Kafka producer is wired
					if err := outboxRepo.MarkProcessed(outboxCtx, msg.ID); err != nil {
						logger.Error("outbox relay: mark processed failed",
							slog.String("id", msg.ID),
							slog.String("error", err.Error()),
						)
					}
				}
			}
		}
	}()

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
