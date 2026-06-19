package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/config"
	delivery "github.com/zoiko/zoikonex/services/billing-invoice/internal/delivery/http"
	pgrepo "github.com/zoiko/zoikonex/services/billing-invoice/internal/repository/postgres"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/repository/tax"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/usecase/billing"

	"github.com/zoiko/zoikonex/packages/platform/telemetry"
	"time")

func main() {
	_ = godotenv.Load()

	// Initialize OpenTelemetry (ZN-ADR-012)
	otelCtx, otelCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer otelCancel()
	shutdownTelemetry, err := telemetry.InitTracer(otelCtx, "billing-invoice")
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


	logger := telemetry.SetupLogger("billing-invoice")
	slog.SetDefault(logger)

	cfg := config.Load()
	logger.Info("starting billing & invoice service", slog.String("http_addr", cfg.HTTPAddr))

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

	// ─── Repositories ────────────────────────────────────────────────────────
	repo := pgrepo.NewInvoiceRepository(pool)
	txManager := pgrepo.NewTxManager(pool)

	// ─── Tax Jurisdiction REST Client ─────────────────────────────────────────
	var taxClient tax.Client
	if cfg.TaxJurisdictionURL != "" {
		taxClient = tax.NewHTTPClient(cfg.TaxJurisdictionURL)
		logger.Info("tax jurisdiction HTTP client initialized", slog.String("url", cfg.TaxJurisdictionURL))
	} else {
		taxClient = tax.NewNoOpClient()
		logger.Warn("TAX_JURISDICTION_URL not set — using NoOpClient (dev fallback)")
	}

	// ─── Use Cases ───────────────────────────────────────────────────────────
	usecase := billing.NewBillingUsecase(repo, txManager, taxClient)

	// ─── HTTP REST Gateway ───────────────────────────────────────────────────
	verifier, err := delivery.NewJWTVerifier(cfg.IdentityJWKSURL)
	if err != nil {
		logger.Error("failed to build JWT verifier", slog.String("error", err.Error()))
		os.Exit(1)
	}
	if cfg.IdentityJWKSURL == "" {
		logger.Warn("IDENTITY_JWKS_URL not set — using a local dev signing key; identity-tenancy tokens will NOT verify")
	}
	handler := delivery.NewHTTPHandler(logger, usecase)
	server := delivery.NewHTTPServer(cfg, logger, handler, verifier)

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
	logger.Info("billing-invoice service stopped gracefully")
}
