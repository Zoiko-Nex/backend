package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
	googlegrpc "google.golang.org/grpc"

	"zoikonex/partner-settlement/internal/config"
	grpcDelivery "zoikonex/partner-settlement/internal/delivery/grpc"
	httpDelivery "zoikonex/partner-settlement/internal/delivery/http"
	pgstore "zoikonex/partner-settlement/internal/repository/postgres"
	costlineUC "zoikonex/partner-settlement/internal/usecase/costline"
	disputeUC "zoikonex/partner-settlement/internal/usecase/dispute"
	settlementrunUC "zoikonex/partner-settlement/internal/usecase/settlementrun"
)

func main() {
	_ = godotenv.Load()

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
	txManager := pgstore.NewTxManager(pool)

	costLineRepo := pgstore.NewPartnerCostLineRepository(pool)
	runRepo := pgstore.NewSettlementRunRepository(pool)
	disputeRepo := pgstore.NewSettlementDisputeRepository(pool)
	outboxRepo := pgstore.NewOutboxRepository(pool)

	// ─── Idempotency Store ───────────────────────────────────────────────────
	idempotencyRepo := pgstore.NewIdempotencyRepository(pool)

	// ─── Use Cases ───────────────────────────────────────────────────────────
<<<<<<< HEAD
	costlineUsecase     := costlineUC.NewCostLineUsecase(costLineRepo, outboxRepo, txManager)
	settlementRunUsecase := settlementrunUC.NewSettlementRunUsecase(runRepo, outboxRepo, costLineRepo, txManager)
	disputeUsecase      := disputeUC.NewDisputeUsecase(disputeRepo, outboxRepo, txManager)

	// ─── HTTP REST Gateway ───────────────────────────────────────────────────
	httpHandler := httpDelivery.NewHTTPHandler(
		logger,
		costlineUsecase,
		settlementRunUsecase,
		disputeUsecase,
		idempotencyRepo,
		cfg.EvidenceLedgerURL,
		cfg.JurisdictionPolicyURL,
	)
	httpServer := httpDelivery.NewHTTPServer(cfg, logger, httpHandler)
=======
	costlineUsecase := costlineUC.NewCostLineUsecase(costLineRepo, outboxRepo, txManager)
	settlementRunUsecase := settlementrunUC.NewSettlementRunUsecase(runRepo, outboxRepo, txManager)
	disputeUsecase := disputeUC.NewDisputeUsecase(disputeRepo, outboxRepo, txManager)

	// ─── HTTP REST Gateway ───────────────────────────────────────────────────
	jwtVerifier, err := httpDelivery.NewJWTVerifier(cfg.IdentityJWKSURL)
	if err != nil {
		logger.Error("failed to initialize JWT verifier", slog.String("error", err.Error()))
		os.Exit(1)
	}

	httpHandler := httpDelivery.NewHTTPHandler(logger, costlineUsecase, settlementRunUsecase, disputeUsecase)
	httpServer := httpDelivery.NewHTTPServer(cfg, logger, httpHandler, jwtVerifier)
>>>>>>> 131db72af56a5ad2cbbd9f08b3b0ca3dced0a37a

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
	ctx, cancelOutbox := context.WithCancel(context.Background())
	defer cancelOutbox()
	go func() {
		logger.Info("outbox relay started", slog.Duration("poll_interval", cfg.OutboxPollInterval))
		ticker := time.NewTicker(cfg.OutboxPollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				logger.Info("outbox relay stopped")
				return
			case <-ticker.C:
				pending, err := outboxRepo.GetPending(ctx, cfg.OutboxBatchSize)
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
					if err := outboxRepo.MarkProcessed(ctx, msg.ID); err != nil {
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
		if err := httpServer.Start(); err != nil {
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
