package main

import (
	"context"

	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
	"github.com/zoiko/zoikonex/services/evidence-ledger/internal/config"
	delivery "github.com/zoiko/zoikonex/services/evidence-ledger/internal/delivery/http"
	"github.com/zoiko/zoikonex/services/evidence-ledger/internal/domain/evidence"
	pgrepo "github.com/zoiko/zoikonex/services/evidence-ledger/internal/repository/postgres"
	"github.com/zoiko/zoikonex/services/evidence-ledger/internal/usecase"
)

func main() {
	_ = godotenv.Load()

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	cfg := config.Load()
	logger.Info("starting evidence ledger service", slog.String("http_addr", cfg.HTTPAddr))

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
	logger.Info("postgres connected successfully")

	// ─── Repositories & Signer ────────────────────────────────────────────────
	repo := pgrepo.NewEvidenceRepository(pool)
	signer := evidence.NewHMACSigner(cfg.SigningHMACKey)

	// ─── Use Cases ───────────────────────────────────────────────────────────
	appendUC := usecase.NewAppendUseCase(repo, signer)
	verifyUC := usecase.NewVerifyUseCase(repo, signer)

	// ─── HTTP REST Gateway ───────────────────────────────────────────────────
	handler := delivery.NewHTTPHandler(logger, appendUC, verifyUC)
	server := delivery.NewHTTPServer(cfg, logger, handler)

	// ─── Start + Graceful Shutdown ────────────────────────────────────────────
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		if err := server.Start(); err != nil {
			logger.Error("HTTP server terminated unexpectedly", slog.String("error", err.Error()))
		}
	}()

	sig := <-quit
	logger.Info("shutdown signal received", slog.String("signal", sig.String()))

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.GracefulShutdownTimeout)
	defer cancel()

	if err := server.Shutdown(shutdownCtx); err != nil {
		logger.Error("HTTP server shutdown failed", slog.String("error", err.Error()))
	}
	logger.Info("evidence-ledger service stopped gracefully")
}
