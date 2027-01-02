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
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/delivery/kafka"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/repository/catalogue"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/repository/checks"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/repository/customeraccount"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/repository/emails"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/repository/payments"
	pgrepo "github.com/zoiko/zoikonex/services/billing-invoice/internal/repository/postgres"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/repository/tax"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/usecase/billing"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/usecase/recurring"

	"fmt"
	"github.com/zoiko/zoikonex/packages/platform/eventfeed"
	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"
	"github.com/zoiko/zoikonex/packages/platform/healthcheck"
	"github.com/zoiko/zoikonex/packages/platform/idempotency"
	"github.com/zoiko/zoikonex/packages/platform/outboxrelay"
	"github.com/zoiko/zoikonex/packages/platform/serviceclient"
	"github.com/zoiko/zoikonex/packages/platform/telemetry"
	"net"
	"time"
)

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
	if err := cfg.Validate(); err != nil {
		logger.Error("invalid configuration", slog.String("error", err.Error()))
		os.Exit(1)
	}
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
	} else if cfg.AllowFallbackTax {
		taxClient = tax.NewNoOpClient()
		logger.Warn("tax determination: FALLBACK (invents a flat 10%) — BILLING_ALLOW_FALLBACK_TAX=true; NOT for production")
	} else {
		// Fail closed, as the payments provider gateway does: the NoOp client
		// fabricates a tax amount and reports it as a determination, and nothing
		// downstream reads its IsFallback marker, so a wrong invoice is
		// indistinguishable from a correct one.
		logger.Error("no tax determination configured: set TAX_JURISDICTION_URL, or BILLING_ALLOW_FALLBACK_TAX=true for dev. Refusing to start and invoice without tax.")
		os.Exit(1)
	}

	// ─── Use Cases ───────────────────────────────────────────────────────────
	accountClient := customeraccount.NewHTTPClient(cfg.CustomerAccountURL)
	logger.Info("customer-account HTTP client initialized", slog.String("url", cfg.CustomerAccountURL))
	monthly := recurring.New(recurringDeps(cfg, logger, pool, repo, txManager, accountClient))
	usecase := billing.NewBillingUsecase(repo, txManager, taxClient, accountClient, billing.WithBalance(monthly.Refresh),
		billing.WithIssueCheck(monthly.RequireBillDetails))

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

	// ─── Idempotency store (P1-4) ─────────────────────────────────────────────
	idemStore := pgrepo.NewIdempotencyStore(pool)

	// ─── Shared Health Check ──────────────────────────────────────────────────
	healthHandler := healthcheck.New("billing-invoice").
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

	server := delivery.NewHTTPServer(cfg, logger, handler, delivery.NewRecurringHandler(monthly), verifier, healthHandler, idemStore)

	// ─── Outbox Relay ─────────────────────────────────────────────────────────
	relayAdapter := &outboxRelayAdapter{repo: repo, pool: pool}
	relay := outboxrelay.New(relayAdapter, cfg.KafkaBrokers, nil, logger)
	relay.SetPollInterval(cfg.OutboxPollInterval)
	relay.SetBatchSize(cfg.OutboxBatchSize)

	outboxCtx, cancelOutbox := context.WithCancel(context.Background())
	defer cancelOutbox()
	go relay.Start(outboxCtx)

	// ─── Idempotency Retention Sweeper ────────────────────────────────────────
	// Prune completed idempotency keys older than the retention window so the
	// table does not grow unbounded (the retry window is far shorter than 72h).
	idemSweeper := idempotency.NewSweeper(idemStore, 72*time.Hour, time.Hour, logger)
	go idemSweeper.Run(outboxCtx)

	// ─── Payment Settlements ──────────────────────────────────────────────────
	if len(cfg.KafkaBrokers) > 0 {
		for _, feed := range []kafka.Feed{kafka.Settlements(monthly), kafka.MissedPayments(monthly), kafka.Refunds(monthly), kafka.Reversals(monthly),
			kafka.LineActions(monthly), kafka.InternalLines(monthly)} {
			go eventfeed.Run(outboxCtx, cfg.KafkaBrokers, feed, logger)
		}
	} else {
		logger.Error("KAFKA_BROKERS not set: payments are not recorded on invoices")
	}

	// ─── Monthly Billing (backend #227) ───────────────────────────────────────
	// Every hour, so each brand is billed soon after its own midnight on the 1st
	// and a month missed while the service was down is caught up.
	if monthly.Ready() {
		go monthly.Start(outboxCtx, time.Hour, logger)
	} else {
		logger.Error("monthly billing is OFF: set IDENTITY_TOKEN_URL, BILLING_CLIENT_ID, BILLING_CLIENT_SECRET and EVIDENCE_LEDGER_GRPC_ADDR")
	}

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

// recurringDeps wires monthly billing. Tax and Evidence stay nil when they are
// not configured, and monthly billing then refuses to run.
func recurringDeps(cfg config.Config, logger *slog.Logger, pool *pgxpool.Pool, repo pgrepo.InvoiceRepository, tx pgrepo.TxManager, accounts customeraccount.Client) recurring.Deps {
	d := recurring.Deps{Repo: pgrepo.NewRecurringRepository(pool), Invoices: repo, Tx: tx,
		Catalogue: catalogue.NewHTTPClient(cfg.CatalogueURL), Accounts: accountLocator{accounts}}
	sc := serviceclient.Config{BaseURL: cfg.TaxJurisdictionURL, TokenURL: cfg.IdentityTokenURL,
		ClientID: cfg.BillingClientID, ClientSecret: cfg.BillingClientSecret}
	if sc.Complete() {
		d.Tax = tax.NewServiceClient(sc)
	}
	sc.BaseURL = cfg.PaymentsURL
	if sc.Complete() {
		d.Refunds = payments.Refunds{Client: serviceclient.New(sc, nil)}
	} else {
		logger.Error("approved refunds wait: set PAYMENTS_URL, IDENTITY_TOKEN_URL, BILLING_CLIENT_ID and BILLING_CLIENT_SECRET")
	}
	if sc.BaseURL = cfg.CustomerAccountURL; sc.Complete() {
		d.Emails = emails.Client{Service: serviceclient.New(sc, nil)}
	} else {
		logger.Error("no bill is emailed: set CUSTOMER_ACCOUNT_URL, IDENTITY_TOKEN_URL, BILLING_CLIENT_ID and BILLING_CLIENT_SECRET")
	}
	if sc.BaseURL = cfg.DunningURL; sc.Complete() {
		d.Disputes = checks.Disputes{Client: serviceclient.New(sc, nil)}
	}
	if sc.BaseURL = cfg.FinanceLedgerURL; sc.Complete() {
		d.Periods = checks.Periods{Client: serviceclient.New(sc, nil)}
	}
	if cfg.EvidenceLedgerGRPCAddr != "" {
		c, _, err := evidenceclient.Dial(cfg.EvidenceLedgerGRPCAddr)
		if err != nil {
			logger.Error("evidence ledger address is not usable; bill runs and write-offs are refused", slog.String("error", err.Error()))
			return d
		}
		d.Evidence = c
	}
	return d
}

type accountLocator struct{ client customeraccount.Client }

func (a accountLocator) AccountLocation(ctx context.Context, accountID, customerID string) (string, string, error) {
	return billing.AccountLocation(ctx, a.client, accountID, customerID)
}

// outboxRelayAdapter adapts the service's invoice repository to the platform outbox relay.
type outboxRelayAdapter struct {
	repo pgrepo.InvoiceRepository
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
	_, err := a.pool.Exec(ctx, `UPDATE billing.outbox SET status = 'FAILED' WHERE id = $1::uuid`, id)
	return err
}
