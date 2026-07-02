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
	grpcdelivery "zoikonex/evidence-ledger/internal/delivery/grpc"
	httpdelivery "zoikonex/evidence-ledger/internal/delivery/http"
	"zoikonex/evidence-ledger/internal/domain/evidence"
	pgrepo "zoikonex/evidence-ledger/internal/repository/postgres"
	"zoikonex/evidence-ledger/internal/usecase"

	"fmt"
	"github.com/zoiko/zoikonex/packages/platform/healthcheck"
	"github.com/zoiko/zoikonex/packages/platform/telemetry"
	"net"
	"time"
)

func main() {
	_ = godotenv.Load()

	// Initialize OpenTelemetry (ZN-ADR-012)
	otelCtx, otelCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer otelCancel()
	shutdownTelemetry, err := telemetry.InitTracer(otelCtx, "evidence-ledger")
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

	logger := telemetry.SetupLogger("evidence-ledger")
	slog.SetDefault(logger)

	cfg := config.Load()
	if err := cfg.Validate(); err != nil {
		logger.Error("invalid configuration", slog.String("error", err.Error()))
		os.Exit(1)
	}
	logger.Info("starting evidence-ledger service",
		slog.String("http_addr", cfg.HTTPAddr),
		slog.String("grpc_addr", cfg.GRPCAddr),
	)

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

	// RSA-PSS signer: loads the private key from a PEM file (required in prod),
	// registers rotated-out public keys from the trusted-keys dir so historical
	// records still verify, and only allows an ephemeral key when explicitly
	// opted in (dev/CI). Verify resolves the public key by the record's key_id.
	signer, err := evidence.NewRSASigner(cfg.EvidenceSigningKeyPath, cfg.EvidenceTrustedKeysDir, cfg.EvidenceAllowEphemeralKey)
	if err != nil {
		logger.Error("evidence RSA signer init failed", slog.String("error", err.Error()))
		os.Exit(1)
	}

	// ─── Use Cases ────────────────────────────────────────────────────────────────
	appendUC := usecase.NewAppendUseCase(repo, signer, txm)
	verifyUC := usecase.NewVerifyUseCase(repo, signer)

	// ─── JWT Verifier (dev mode if no IDENTITY_JWKS_URL) ─────────────────────────
	jwtVerifier, err := httpdelivery.NewJWTVerifier(cfg.IdentityJWKSURL)
	if err != nil {
		logger.Error("JWT verifier init failed", slog.String("error", err.Error()))
		os.Exit(1)
	}
	if cfg.IdentityJWKSURL == "" {
		logger.Warn("IDENTITY_JWKS_URL not set — running in dev mode with auto-generated RSA key")
	}

	// ─── HTTP REST Gateway ────────────────────────────────────────────────────────
	httpHandler := httpdelivery.NewHTTPHandler(logger, appendUC, verifyUC, repo)

	// ─── Shared Health Check ──────────────────────────────────────────────────
	healthHandler := healthcheck.New("evidence-ledger").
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

	httpServer := httpdelivery.NewHTTPServer(cfg, logger, httpHandler, jwtVerifier, healthHandler)

	// ─── gRPC Server ─────────────────────────────────────────────────────────────
	grpcServer := grpcdelivery.NewGRPCServer(cfg.GRPCAddr, logger, appendUC, verifyUC)

	// ─── Start + Graceful Shutdown ────────────────────────────────────────────────
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		if err := grpcServer.Start(); err != nil {
			logger.Error("gRPC server error", slog.String("error", err.Error()))
		}
	}()

	go func() {
		if err := httpServer.Start(); err != nil {
			logger.Error("HTTP server error", slog.String("error", err.Error()))
		}
	}()

	sig := <-quit
	logger.Info("shutdown signal received", slog.String("signal", sig.String()))

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.GracefulShutdownTimeout)
	defer cancel()

	grpcServer.Shutdown()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		logger.Error("HTTP server shutdown error", slog.String("error", err.Error()))
	}
	logger.Info("evidence-ledger stopped gracefully")
}
