package main

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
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
	careersUC "zoikonex/request-forms/internal/usecase/careers"
	contactUC "zoikonex/request-forms/internal/usecase/contactus"
	demoUC "zoikonex/request-forms/internal/usecase/demorequest"
	pressUC "zoikonex/request-forms/internal/usecase/pressmedia"
	termsUC "zoikonex/request-forms/internal/usecase/termsservices"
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

	// Log WHICH database this server connects to (host + db name only — never
	// the password). This makes "wrong database" mistakes impossible to miss.
	if u, perr := url.Parse(cfg.PostgresDSN); perr == nil {
		logger.Info("postgres target",
			slog.String("host", u.Host),
			slog.String("db", strings.TrimPrefix(u.Path, "/")),
		)
	}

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

	// Ensure career_applications.role exists on the DB this server actually uses.
	// Idempotent (ADD COLUMN IF NOT EXISTS) — safe to run on every startup, and
	// guarantees the column is on the correct database because it goes through
	// the very same connection pool the rest of the app uses.
	if _, err := pool.Exec(context.Background(), `
		ALTER TABLE request_forms.career_applications
			ADD COLUMN IF NOT EXISTS role VARCHAR(255)`); err != nil {
		logger.Error("failed to ensure career_applications.role column", slog.String("error", err.Error()))
		os.Exit(1)
	}
	logger.Info("schema check: career_applications.role present")

	// ─── Wiring ───────────────────────────────────────────────────────────────
	repo := pgstore.NewDemoRequestRepository(pool)
	pressRepo := pgstore.NewPressMediaRepository(pool)
	contactRepo := pgstore.NewContactUsRepository(pool)
	careersRepo := pgstore.NewCareersRepository(pool)
	termsRepo := pgstore.NewTermsServicesRepository(pool)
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
	contactMailer := mailer.NewContactUsMailer(mailCfg)
	careersMailer := mailer.NewCareersMailer(mailCfg)
	termsMailer := mailer.NewTermsServicesMailer(mailCfg)
	usecase := demoUC.NewUsecase(repo, smtpMailer, cfg.AdminEmail, logger)
	pressUsecase := pressUC.NewUsecase(pressRepo, pressMailer, cfg.AdminEmail, logger)
	contactUsecase := contactUC.NewUsecase(contactRepo, contactMailer, cfg.AdminEmail, logger)
	careersUsecase := careersUC.NewUsecase(careersRepo, careersMailer, cfg.AdminEmail, logger)
	termsUsecase := termsUC.NewUsecase(termsRepo, termsMailer, cfg.AdminEmail, logger)
	handler := httpDelivery.NewHTTPHandler(logger, usecase, pressUsecase, contactUsecase, careersUsecase, termsUsecase)

	// ─── Shared Health Check ──────────────────────────────────────────────────
	healthHandler := healthcheck.New("request-forms").
		AddCheck("postgres", healthcheck.Hard, func(ctx context.Context) error {
			return pool.Ping(ctx)
		})

	// Reads of submissions (leads, résumés) need a verified identity-tenancy
	// token. Fails closed: no IDENTITY_JWKS_URL means no boot, unless
	// ALLOW_DEV_JWT=true for local development.
	verifier, err := httpDelivery.NewJWTVerifier(cfg.IdentityJWKSURL)
	if err != nil {
		logger.Error("JWT verifier", "error", err)
		os.Exit(1)
	}

	httpServer := httpDelivery.NewHTTPServer(cfg, logger, handler, healthHandler, verifier)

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
