package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
	"zoikonex/evidence-ledger/internal/config"
	delivery "zoikonex/evidence-ledger/internal/delivery/http"
	"zoikonex/evidence-ledger/internal/domain/evidence"
	pgrepo "zoikonex/evidence-ledger/internal/repository/postgres"
	"zoikonex/evidence-ledger/internal/usecase"
)

func main() {
	_ = godotenv.Load()

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	cfg := config.Load()
	logger.Info("starting evidence-ledger service", slog.String("http_addr", cfg.HTTPAddr))

	// ─── PostgreSQL ──────────────────────────────────────────────────────────────
	pool, err := pgxpool.New(context.Background(), cfg.PostgresDSN)
	if err != nil {
		logger.Error("postgres pool create failed", slog.String("error", err.Error()))
		os.Exit(1)
	}
	defer pool.Close()
	if err := pool.Ping(context.Background()); err != nil {
		logger.Error("postgres ping failed", slog.String("error", err.Error()))
		os.Exit(1)
	}
	logger.Info("postgres connected")

	// ─── Repositories & Signer ───────────────────────────────────────────────────
	repo := pgrepo.NewEvidenceRepository(pool)
	txm := pgrepo.NewTxManager(pool)
	signer := evidence.NewHMACSigner(cfg.SigningHMACKey)

	// ─── Use Cases ────────────────────────────────────────────────────────────────
	appendUC := usecase.NewAppendUseCase(repo, signer, txm)
	verifyUC := usecase.NewVerifyUseCase(repo, signer)

	// ─── JWT Verifier (dev mode if no IDENTITY_JWKS_URL) ─────────────────────────
	jwtVerifier, err := delivery.NewJWTVerifier(cfg.IdentityJWKSURL)
	if err != nil {
		logger.Error("JWT verifier init failed", slog.String("error", err.Error()))
		os.Exit(1)
	}
	if cfg.IdentityJWKSURL == "" {
		logger.Warn("IDENTITY_JWKS_URL not set — running in dev mode with auto-generated RSA key")
	}

	// ─── HTTP REST Gateway ────────────────────────────────────────────────────────
	handler := delivery.NewHTTPHandler(logger, appendUC, verifyUC, repo)
	server := delivery.NewHTTPServer(cfg, logger, handler, jwtVerifier)

	// ─── Start + Graceful Shutdown ────────────────────────────────────────────────
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		if err := server.Start(); err != nil {
			logger.Error("HTTP server error", slog.String("error", err.Error()))
		}
	}()

	sig := <-quit
	logger.Info("shutdown signal received", slog.String("signal", sig.String()))

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.GracefulShutdownTimeout)
	defer cancel()

	if err := server.Shutdown(shutdownCtx); err != nil {
		logger.Error("HTTP server shutdown error", slog.String("error", err.Error()))
	}
	logger.Info("evidence-ledger stopped gracefully")
}
