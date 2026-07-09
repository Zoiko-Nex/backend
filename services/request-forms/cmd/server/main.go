package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"

	"github.com/zoiko/zoikonex/packages/platform/healthcheck"
	"github.com/zoiko/zoikonex/packages/platform/telemetry"

	"zoikonex/request-forms/internal/config"
	httpDelivery "zoikonex/request-forms/internal/delivery/http"
	"zoikonex/request-forms/internal/mailer"
	pgstore "zoikonex/request-forms/internal/repository/postgres"
	demoUC "zoikonex/request-forms/internal/usecase/demorequest"
	pressUC "zoikonex/request-forms/internal/usecase/pressmedia"
)

func main() {
	_ = godotenv.Load()

	// ─── OpenTelemetry (ZN-ADR-012) ───────────────────────────────────────────
	otelCtx, otelCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer otelCancel()
	shutdownTelemetry, err := telemetry.InitTracer(otelCtx, "request-forms")
	if err != nil {
		slog.Error("failed to initialize OpenTelemetry", slog.String("error", err.Error()))
	} else {
		defer func() {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := shutdownTelemetry(shutdownCtx); err != nil {
				slog.Error("failed to shutdown OpenTelemetry", slog.String("error", err.Error()))
			}
		}()
	}

	// ─── Logger ───────────────────────────────────────────────────────────────
	logger := telemetry.SetupLogger("request-forms")
	slog.SetDefault(logger)

	// ─── Config ───────────────────────────────────────────────────────────────
	cfg := config.Load()
	if err := cfg.Validate(); err != nil {
		logger.Error("invalid configuration", slog.String("error", err.Error()))
		os.Exit(1)
	}
	logger.Info("configuration loaded",
		slog.String("http_addr", cfg.HTTPAddr),
		slog.String("admin_email", cfg.AdminEmail),
		slog.Bool("smtp_configured", cfg.SMTPHost != ""),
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

	// ─── Wiring ───────────────────────────────────────────────────────────────
	repo := pgstore.NewDemoRequestRepository(pool)
	pressRepo := pgstore.NewPressMediaRepository(pool)
	mailCfg := mailer.Config{
		Host:     cfg.SMTPHost,
		Port:     cfg.SMTPPort,
		Username: cfg.SMTPUsername,
		Password: cfg.SMTPPassword,
		From:     cfg.SMTPFrom,
		UseTLS:   cfg.SMTPUseTLS,
	}
	smtpMailer := mailer.NewSMTPMailer(mailCfg)
	pressMailer := mailer.NewPressMediaMailer(mailCfg)
	usecase := demoUC.NewUsecase(repo, smtpMailer, cfg.AdminEmail, logger)
	pressUsecase := pressUC.NewUsecase(pressRepo, pressMailer, cfg.AdminEmail, logger)
	handler := httpDelivery.NewHTTPHandler(logger, usecase, pressUsecase)

	// ─── Shared Health Check ──────────────────────────────────────────────────
	healthHandler := healthcheck.New("request-forms").
		AddCheck("postgres", healthcheck.Hard, func(ctx context.Context) error {
			return pool.Ping(ctx)
		})

	httpServer := httpDelivery.NewHTTPServer(cfg, logger, handler, healthHandler)

	// ─── Start + Graceful Shutdown ────────────────────────────────────────────
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		if err := httpServer.Start(); err != nil && err != http.ErrServerClosed {
			logger.Error("REST HTTP Gateway terminated with error", slog.String("error", err.Error()))
		}
	}()

	sig := <-quit
	logger.Info("shutdown signal received", slog.String("signal", sig.String()))

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		logger.Error("REST HTTP Gateway shutdown error", slog.String("error", err.Error()))
	}
	logger.Info("REST HTTP Gateway stopped gracefully")
}
