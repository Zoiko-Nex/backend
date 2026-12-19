package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"zoikonex/revenue-assurance/internal/repository/sources"
	carrierbillingUC "zoikonex/revenue-assurance/internal/usecase/carrierbilling"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"

	"zoikonex/revenue-assurance/internal/config"
	httpDelivery "zoikonex/revenue-assurance/internal/delivery/http"
	"zoikonex/revenue-assurance/internal/domain/reconciliation"
	pgstore "zoikonex/revenue-assurance/internal/repository/postgres"
	leakageUC "zoikonex/revenue-assurance/internal/usecase/leakage"
	reconciliationUC "zoikonex/revenue-assurance/internal/usecase/reconciliation"
	ruleUC "zoikonex/revenue-assurance/internal/usecase/rule"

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
	shutdownTelemetry, err := telemetry.InitTracer(otelCtx, "revenue-assurance")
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

	logger := telemetry.SetupLogger("revenue-assurance")
	slog.SetDefault(logger)

	cfg := config.Load()
	if err := cfg.Validate(); err != nil {
		logger.Error("invalid configuration", slog.String("error", err.Error()))
		os.Exit(1)
	}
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
	reconRepo := pgstore.NewReconciliationRunRepository(pool)
	leakageRepo := pgstore.NewLeakageCaseRepository(pool)
	ruleRepo := pgstore.NewAssuranceRuleRepository(pool)
	outboxRepo := pgstore.NewOutboxRepository(pool)

	// ─── Use Cases ───────────────────────────────────────────────────────────
	reconUsecase := reconciliationUC.NewReconciliationUsecase(reconRepo, outboxRepo, txManager)
	leakageUsecase := leakageUC.NewLeakageCaseUsecase(leakageRepo, outboxRepo, txManager)
	ruleUsecase := ruleUC.NewAssuranceRuleUsecase(ruleRepo, outboxRepo, txManager)

	// ─── HTTP REST Gateway ───────────────────────────────────────────────────
	jwtVerifier, err := httpDelivery.NewJWTVerifier(cfg.IdentityJWKSURL)
	if err != nil {
		logger.Error("failed to initialize JWT verifier", slog.String("error", err.Error()))
		os.Exit(1)
	}

	httpHandler := httpDelivery.NewHTTPHandler(logger, reconUsecase, leakageUsecase, ruleUsecase)
	if cfg.OrderingURL != "" && cfg.IntegrationURL != "" {
		httpHandler.SetCarrierBilling(carrierbillingUC.New(sources.NewOrdering(cfg.OrderingURL, nil),
			sources.NewIntegration(cfg.IntegrationURL, nil), reconUsecase, leakageUsecase))
	} else {
		logger.Warn("carrier to billing check DISABLED: set ORDERING_URL and INTEGRATION_URL")
	}

	// ─── Shared Health Check ──────────────────────────────────────────────────
	healthHandler := healthcheck.New("revenue-assurance").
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

	httpServer := httpDelivery.NewHTTPServer(cfg, logger, httpHandler, jwtVerifier, healthHandler)

	// ─── Outbox Relay ─────────────────────────────────────────────────────────
	relayAdapter := &outboxRelayAdapter{repo: outboxRepo, pool: pool}
	relay := outboxrelay.New(relayAdapter, cfg.KafkaBrokers, nil, logger)
	relay.SetPollInterval(cfg.OutboxPollInterval)
	relay.SetBatchSize(cfg.OutboxBatchSize)

	outboxCtx, cancelOutbox := context.WithCancel(context.Background())
	defer cancelOutbox()
	go relay.Start(outboxCtx)

	// ─── Start + Graceful Shutdown ────────────────────────────────────────────
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		if err := httpServer.Start(); err != nil {
			logger.Error("HTTP server terminated", slog.String("error", err.Error()))
		}
	}()

	sig := <-quit
	logger.Info("shutdown signal received", slog.String("signal", sig.String()))

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.GracefulShutdownTimeout)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		logger.Error("HTTP server shutdown error", slog.String("error", err.Error()))
	}
	logger.Info("revenue-assurance service stopped gracefully")
}

// outboxRelayAdapter adapts the service's outbox repository to the platform outbox relay.
type outboxRelayAdapter struct {
	repo reconciliation.OutboxRepository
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
			PayloadJSON:   []byte(m.PayloadJSON),
		}
	}
	return res, nil
}

func (a *outboxRelayAdapter) MarkProcessed(ctx context.Context, id string) error {
	return a.repo.MarkProcessed(ctx, id)
}

func (a *outboxRelayAdapter) MarkFailed(ctx context.Context, id string, reason string) error {
	_, err := a.pool.Exec(ctx, `UPDATE assurance.outbox SET status = 'FAILED' WHERE id = $1::uuid`, id)
	return err
}
