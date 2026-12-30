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

	"zoikonex/dunning-collections-disputes/internal/config"
	deliveryHTTP "zoikonex/dunning-collections-disputes/internal/delivery/http"
	pgRepo "zoikonex/dunning-collections-disputes/internal/repository/postgres"
	dcUC "zoikonex/dunning-collections-disputes/internal/usecase/dunningcase"
	dispUC "zoikonex/dunning-collections-disputes/internal/usecase/dispute"
	evUC "zoikonex/dunning-collections-disputes/internal/usecase/evidence"

	outboxrelay "github.com/zoiko/zoikonex/packages/platform/outboxrelay"
	"zoikonex/dunning-collections-disputes/internal/domain/outbox"

	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"
	"github.com/zoiko/zoikonex/packages/platform/serviceclient"
	"github.com/zoiko/zoikonex/packages/platform/telemetry"
	"zoikonex/dunning-collections-disputes/internal/repository/upstream"
	missedUC "zoikonex/dunning-collections-disputes/internal/usecase/missedpayment"
	"github.com/zoiko/zoikonex/packages/platform/healthcheck"
	"net"
	"fmt")

func main() {
	// Initialize OpenTelemetry (ZN-ADR-012)
	otelCtx, otelCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer otelCancel()
	shutdownTelemetry, err := telemetry.InitTracer(otelCtx, "dunning-collections-disputes")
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

	logger := telemetry.SetupLogger("dunning-collections-disputes")

	cfg, err := config.Load()
	if err != nil {
		logger.Error("config load failed", slog.String("error", err.Error()))
		os.Exit(1)
	}

	pool, err := pgxpool.New(context.Background(), cfg.DatabaseURL)
	if err != nil {
		logger.Error("db connect failed", slog.String("error", err.Error()))
		os.Exit(1)
	}
	defer pool.Close()

	if err := pool.Ping(context.Background()); err != nil {
		logger.Error("db ping failed", slog.String("error", err.Error()))
		os.Exit(1)
	}

	txMgr := pgRepo.NewTxManager(pool)
	outboxRepo := pgRepo.NewOutboxRepository(pool)
	dunningRepo := pgRepo.NewDunningCaseRepository(pool)
	disputeRepo := pgRepo.NewDisputeRepository(pool)
	evidenceRepo := pgRepo.NewEvidenceRepository(pool)

	dunningUsecase := dcUC.New(dunningRepo, outboxRepo, txMgr)
	disputeUsecase := dispUC.New(disputeRepo, outboxRepo, txMgr)
	evidenceUsecase := evUC.New(evidenceRepo, txMgr)
	missed := missedUC.New(missedDeps(cfg, logger, pool, outboxRepo, txMgr))

	// JWT verifier: federates to identity-tenancy's JWKS in production; falls back
	// to a self-signed dev key when IDENTITY_JWKS_URL is unset (P0-1 / ZN-ADR auth).
	verifier, err := deliveryHTTP.NewJWTVerifier(cfg.IdentityJWKSURL)
	if err != nil {
		logger.Error("jwt verifier init failed", slog.String("error", err.Error()))
		os.Exit(1)
	}
	if cfg.IdentityJWKSURL == "" {
		logger.Warn("IDENTITY_JWKS_URL not set – running in dev JWT mode; identity-tenancy tokens will NOT verify")
	}

	
	// ─── Shared Health Check ──────────────────────────────────────────────────
	healthHandler := healthcheck.New("dunning-collections-disputes").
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

	srv := deliveryHTTP.NewServer(cfg.HTTPAddr, logger, verifier, cfg.AllowedOrigins, dunningUsecase, disputeUsecase, evidenceUsecase, deliveryHTTP.NewMissedPaymentHandler(logger, missed), healthHandler)

	// ─── Outbox Relay ──────────────────────────────────────────────────────────
	// Drains committed PENDING events written in the same DB transaction as each
	// state change (transactional outbox, P0-4) using the shared platform outbox relay.
	relayAdapter := &outboxRelayAdapter{repo: outboxRepo}
	relay := outboxrelay.New(relayAdapter, cfg.KafkaBrokers, nil, logger)
	relay.SetPollInterval(cfg.OutboxPollInterval)
	relay.SetBatchSize(cfg.OutboxBatchSize)

	outboxCtx, cancelOutbox := context.WithCancel(context.Background())
	defer cancelOutbox()
	go relay.Start(outboxCtx)

	if missed.Ready() {
		go missed.Start(outboxCtx, time.Hour, logger)
	} else {
		logger.Error("the missed-payment schedule is OFF: set IDENTITY_TOKEN_URL, DUNNING_CLIENT_ID, DUNNING_CLIENT_SECRET and EVIDENCE_LEDGER_GRPC_ADDR")
	}

	go func() {
		logger.Info("dunning-collections-disputes starting", slog.String("addr", cfg.HTTPAddr))
		if err := srv.Start(); err != nil && err != http.ErrServerClosed {
			logger.Error("server error", slog.String("error", err.Error()))
			os.Exit(1)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	cancelOutbox()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		logger.Error("graceful shutdown failed", slog.String("error", err.Error()))
	}
	logger.Info("server stopped")
}

// missedDeps wires the missed-payment schedule. What is not configured stays
// nil, and the schedule then refuses to run.
func missedDeps(cfg *config.Config, logger *slog.Logger, pool *pgxpool.Pool, ob outbox.Repository, tx pgRepo.TxManager) missedUC.Deps {
	d := missedUC.Deps{Repo: pgRepo.NewMissedPaymentRepository(pool), Outbox: ob, Tx: tx}
	to := func(url string) serviceclient.Config {
		return serviceclient.Config{BaseURL: url, TokenURL: cfg.IdentityTokenURL, ClientID: cfg.DunningClientID, ClientSecret: cfg.DunningClientSecret}
	}
	bills, fraud, customers := to(cfg.BillingURL), to(cfg.FraudRiskURL), to(cfg.CustomerAccountURL)
	if bills.Complete() && fraud.Complete() && customers.Complete() {
		billing := serviceclient.New(bills, nil)
		d.Bills, d.Fees = upstream.Bills{Client: billing}, upstream.Fees{Client: billing}
		customer := serviceclient.New(customers, nil)
		d.Reviews = upstream.Reviews{Fraud: serviceclient.New(fraud, nil), Customers: customer}
		d.Notices = upstream.Notices{Client: customer}
	}
	if cfg.EvidenceLedgerGRPCAddr != "" {
		c, _, err := evidenceclient.Dial(cfg.EvidenceLedgerGRPCAddr)
		if err != nil {
			logger.Error("evidence ledger address is not usable", slog.String("error", err.Error()))
			return d
		}
		d.Evidence = c
	}
	return d
}

// outboxRelayAdapter adapts the service's outbox repository interface to the platform outbox relay.
type outboxRelayAdapter struct {
	repo outbox.Repository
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
	return a.repo.MarkFailed(ctx, id, reason)
}
