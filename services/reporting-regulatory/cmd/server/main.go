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
	"github.com/joho/godotenv"
	googlegrpc "google.golang.org/grpc"

	"zoikonex/reporting-regulatory/internal/config"
	grpcDelivery "zoikonex/reporting-regulatory/internal/delivery/grpc"
	httpDelivery "zoikonex/reporting-regulatory/internal/delivery/http"
	pgstore "zoikonex/reporting-regulatory/internal/repository/postgres"
	exportRepo "zoikonex/reporting-regulatory/internal/repository/postgres"
	exportUC "zoikonex/reporting-regulatory/internal/usecase/export"
)

func main() {
	_ = godotenv.Load()

	// ─── Logger ───────────────────────────────────────────────────────────────
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	// ─── Config ───────────────────────────────────────────────────────────────
	cfg := config.Load()
	logger.Info("configuration loaded",
		slog.String("http_addr", cfg.HTTPAddr),
		slog.String("grpc_addr", cfg.GRPCAddr),
	)

	// ─── PostgreSQL ───────────────────────────────────────────────────────────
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

	// ─── Repositories ─────────────────────────────────────────────────────────
	txManager       := pgstore.NewTxManager(pool)
	exportRepository := exportRepo.NewExportRepository(pool)
	outboxRepository := pgstore.NewOutboxRepository(pool)
	idempotencyRepo  := pgstore.NewIdempotencyRepository(pool)

	// ─── Use Cases ────────────────────────────────────────────────────────────
	exportUsecase := exportUC.NewExportUsecase(exportRepository, outboxRepository, txManager)

	// ─── JWT Verifier ─────────────────────────────────────────────────────────
	jwtVerifier, err := httpDelivery.NewJWTVerifier(cfg.IdentityJWKSURL)
	if err != nil {
		logger.Error("failed to initialize JWT verifier", slog.String("error", err.Error()))
		os.Exit(1)
	}

	// ─── HTTP REST Gateway ───────────────────────────────────────────────────
	httpHandler := httpDelivery.NewHTTPHandler(logger, exportUsecase)
	httpServer  := httpDelivery.NewHTTPServer(cfg, logger, httpHandler, jwtVerifier, idempotencyRepo)

	// ─── gRPC Server ─────────────────────────────────────────────────────────
	interceptorChain := grpcDelivery.ChainUnaryInterceptors(
		grpcDelivery.RecoveryInterceptor(logger),
		grpcDelivery.LoggingInterceptor(logger),
		grpcDelivery.TenantInterceptor(),
	)
	grpcServer := googlegrpc.NewServer(googlegrpc.UnaryInterceptor(interceptorChain))
	// NOTE: proto service registration to be added when .proto definitions land.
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
				pending, err := outboxRepository.GetPending(outboxCtx, cfg.OutboxBatchSize)
				if err != nil {
					logger.Error("outbox relay: get pending failed", slog.String("error", err.Error()))
					continue
				}
				const maxRetries = 5
				for _, msg := range pending {
					logger.Info("outbox relay: publishing event",
						slog.String("id", msg.ID),
						slog.String("event_type", msg.EventType),
					)
					// TODO: publish to Kafka when producer is wired (ADR-010: never publish directly from handler)
					publishErr := error(nil)
					if publishErr != nil {
						// Increment retry_count; set status=FAILED after maxRetries (ADR-010 §2)
						if err := outboxRepository.MarkFailed(outboxCtx, msg.ID, publishErr.Error(), maxRetries); err != nil {
							logger.Error("outbox relay: mark failed error",
								slog.String("id", msg.ID),
								slog.String("error", err.Error()),
							)
						}
						continue
					}
					if err := outboxRepository.MarkProcessed(outboxCtx, msg.ID); err != nil {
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
		logger.Error("failed to open TCP listener", slog.String("addr", cfg.GRPCAddr), slog.String("error", err.Error()))
		os.Exit(1)
	}

	// ─── Start + Graceful Shutdown ────────────────────────────────────────────
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		logger.Info(fmt.Sprintf("gRPC server listening on %s", cfg.GRPCAddr))
		if err := grpcServer.Serve(lis); err != nil {
			logger.Error("gRPC server error", slog.String("error", err.Error()))
		}
	}()

	go func() {
		if err := httpServer.Start(); err != nil && err != http.ErrServerClosed {
			logger.Error("REST HTTP Gateway error", slog.String("error", err.Error()))
		}
	}()

	sig := <-quit
	logger.Info("shutdown signal received", slog.String("signal", sig.String()))

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.GracefulShutdownTimeout)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		logger.Error("HTTP shutdown error", slog.String("error", err.Error()))
	}
	logger.Info("REST HTTP Gateway stopped gracefully")

	grpcServer.GracefulStop()
	logger.Info("gRPC server stopped gracefully")
}
