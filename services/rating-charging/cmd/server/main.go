package main

import (
	"context"
	"github.com/zoiko/zoikonex/services/rating-charging/internal/repository/catalogue"
	"github.com/zoiko/zoikonex/services/rating-charging/internal/repository/customeraccount"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
	"github.com/zoiko/zoikonex/services/rating-charging/internal/config"
	delivery "github.com/zoiko/zoikonex/services/rating-charging/internal/delivery/http"
	pgrepo "github.com/zoiko/zoikonex/services/rating-charging/internal/repository/postgres"
	"github.com/zoiko/zoikonex/services/rating-charging/internal/usecase/rating"

	"fmt"
	"github.com/zoiko/zoikonex/packages/platform/healthcheck"
	"github.com/zoiko/zoikonex/packages/platform/outboxrelay"
	"github.com/zoiko/zoikonex/packages/platform/telemetry"
	"net"
	"time"
)

func main() {
	_ = godotenv.Load()

	// Initialize OpenTelemetry (ZN-ADR-012)
	otelCtx, otelCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer otelCancel()
	shutdownTelemetry, err := telemetry.InitTracer(otelCtx, "rating-charging")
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

	logger := telemetry.SetupLogger("rating-charging")
	slog.SetDefault(logger)

	cfg := config.Load()
	if err := cfg.Validate(); err != nil {
		logger.Error("invalid configuration", slog.String("error", err.Error()))
		os.Exit(1)
	}
	logger.Info("starting rating & charging service", slog.String("http_addr", cfg.HTTPAddr))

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
	repo := pgrepo.NewRatingRepository(pool)
	txManager := pgrepo.NewTxManager(pool)

	// ─── Use Cases ───────────────────────────────────────────────────────────
	usecase := rating.NewRatingUsecase(repo, txManager, catalogue.NewHTTPClient(cfg.CatalogueURL), customeraccount.NewHTTPClient(cfg.CustomerAccountURL))

	// ─── HTTP REST Gateway ───────────────────────────────────────────────────
	handler := delivery.NewHTTPHandler(logger, usecase)

	// ─── Shared Health Check ──────────────────────────────────────────────────
	healthHandler := healthcheck.New("rating-charging").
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

	// ─── JWT verifier (tenant comes from the verified token, never a header) ──
	verifier, err := delivery.NewJWTVerifier(cfg.IdentityJWKSURL)
	if err != nil {
		logger.Error("failed to initialize JWT verifier (set IDENTITY_JWKS_URL, or ALLOW_DEV_JWT=true for local dev)", slog.String("error", err.Error()))
		os.Exit(1)
	}

	server := delivery.NewHTTPServer(cfg, logger, handler, healthHandler, verifier)

	// ─── Outbox Relay ─────────────────────────────────────────────────────────
	relayAdapter := &outboxRelayAdapter{repo: repo, pool: pool}
	relay := outboxrelay.New(relayAdapter, cfg.KafkaBrokers, nil, logger)
	relay.SetPollInterval(cfg.OutboxPollInterval)
	relay.SetBatchSize(cfg.OutboxBatchSize)

	outboxCtx, cancelOutbox := context.WithCancel(context.Background())
	defer cancelOutbox()
	go relay.Start(outboxCtx)

	// ─── OCS reservation-expiry sweeper ───────────────────────────────────────
	// Releases funds held by reservations whose window has passed (CLAUDE.md §8).
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-outboxCtx.Done():
				return
			case <-ticker.C:
				n, err := usecase.ExpireStaleReservations(outboxCtx, 500)
				if err != nil {
					logger.Error("reservation expiry sweep failed", slog.String("error", err.Error()))
				} else if n > 0 {
					logger.Info("released expired reservations", slog.Int("count", n))
				}
			}
		}
	}()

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
	logger.Info("rating-charging service stopped gracefully")
}

// outboxRelayAdapter adapts the service's outbox repository to the platform outbox relay.
type outboxRelayAdapter struct {
	repo pgrepo.RatingRepository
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
	_, err := a.pool.Exec(ctx, `UPDATE rating.outbox SET status = 'FAILED' WHERE id = $1::uuid`, id)
	return err
}
