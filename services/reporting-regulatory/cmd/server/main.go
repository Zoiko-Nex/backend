package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"zoikonex/reporting-regulatory/internal/repository/figures"
	"zoikonex/reporting-regulatory/internal/repository/sources"
	"zoikonex/reporting-regulatory/internal/usecase/fccmetrics"
	"zoikonex/reporting-regulatory/internal/usecase/monthlymail"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
	googlegrpc "google.golang.org/grpc"

	"zoikonex/reporting-regulatory/internal/config"
	grpcDelivery "zoikonex/reporting-regulatory/internal/delivery/grpc"
	httpDelivery "zoikonex/reporting-regulatory/internal/delivery/http"
	pgstore "zoikonex/reporting-regulatory/internal/repository/postgres"
	exportUC "zoikonex/reporting-regulatory/internal/usecase/export"

	outboxrelay "github.com/zoiko/zoikonex/packages/platform/outboxrelay"
	"zoikonex/reporting-regulatory/internal/domain/outbox"

	"github.com/zoiko/zoikonex/packages/platform/healthcheck"
	"github.com/zoiko/zoikonex/packages/platform/mailer"
	"github.com/zoiko/zoikonex/packages/platform/serviceclient"
	"github.com/zoiko/zoikonex/packages/platform/telemetry"
	"time"
)

func main() {
	_ = godotenv.Load()

	// Initialize OpenTelemetry (ZN-ADR-012)
	otelCtx, otelCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer otelCancel()
	shutdownTelemetry, err := telemetry.InitTracer(otelCtx, "reporting-regulatory")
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

	// ─── Logger ───────────────────────────────────────────────────────────────
	logger := telemetry.SetupLogger("reporting-regulatory")
	slog.SetDefault(logger)

	// ─── Config ───────────────────────────────────────────────────────────────
	cfg := config.Load()
	if err := cfg.Validate(); err != nil {
		logger.Error("invalid configuration", slog.String("error", err.Error()))
		os.Exit(1)
	}
	logger.Info("configuration loaded",
		slog.String("http_addr", cfg.HTTPAddr),
		slog.String("grpc_addr", cfg.GRPCAddr),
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

	// ─── Repositories ─────────────────────────────────────────────────────────
	txManager := pgstore.NewTxManager(pool)
	exportRepository := pgstore.NewExportRepository(pool)
	outboxRepository := pgstore.NewOutboxRepository(pool)
	idempotencyRepo := pgstore.NewIdempotencyRepository(pool)

	// ─── Use Cases ────────────────────────────────────────────────────────────
	exportUsecase := exportUC.NewExportUsecase(exportRepository, outboxRepository, txManager)

	// ─── JWT Verifier ─────────────────────────────────────────────────────────
	jwtVerifier, err := httpDelivery.NewJWTVerifier(cfg.IdentityJWKSURL)
	if err != nil {
		logger.Error("failed to initialize JWT verifier", slog.String("error", err.Error()))
		os.Exit(1)
	}

	// ─── HTTP REST Gateway ───────────────────────────────────────────────────
	// FCC SIM-change record (backend #196): reads each figure from its owner.
	var fccUsecase fccmetrics.Usecase
	srcCfg := sources.Config{CustomerAccountURL: cfg.CustomerAccountURL, IntegrationURL: cfg.IntegrationURL, FraudRiskURL: cfg.FraudRiskURL}
	if srcCfg.Complete() {
		fccUsecase = fccmetrics.New(sources.New(srcCfg, nil), exportRepository, pgstore.NewExportContentRepository(pool),
			outboxRepository, txManager, exportUC.NewID)
	} else {
		logger.Warn("FCC SIM-change record DISABLED: set CUSTOMER_ACCOUNT_URL, INTEGRATION_URL and FRAUD_RISK_URL")
	}
	httpHandler := httpDelivery.NewHTTPHandler(logger, exportUsecase, fccUsecase)

	// The monthly figures by email (issue #114).
	monthly := &monthlymail.Usecase{Repo: pgstore.NewMonthlyMailRepository(pool), Outbox: outboxRepository, Tx: txManager, Now: time.Now, Log: logger}
	account := serviceclient.Config{BaseURL: cfg.BillingURL, TokenURL: cfg.IdentityTokenURL, ClientID: cfg.ClientID, ClientSecret: cfg.ClientSecret}
	ordering := account
	ordering.BaseURL = cfg.OrderURL
	if account.Complete() && ordering.Complete() {
		monthly.Figures = figures.Client{Billing: serviceclient.New(account, nil), Ordering: serviceclient.New(ordering, nil)}
	}
	if mailCfg, ok := mailer.ConfigFromEnv(); ok {
		monthly.Mail = mailer.NewSender(mailCfg, logger)
	}
	httpHandler.MonthlyMail = monthly

	// ─── Shared Health Check ──────────────────────────────────────────────────
	healthHandler := healthcheck.New("reporting-regulatory").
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

	httpServer := httpDelivery.NewHTTPServer(cfg, logger, httpHandler, jwtVerifier, idempotencyRepo, healthHandler)

	// ─── gRPC Server ─────────────────────────────────────────────────────────
	interceptorChain := grpcDelivery.ChainUnaryInterceptors(
		grpcDelivery.RecoveryInterceptor(logger),
		grpcDelivery.LoggingInterceptor(logger),
		grpcDelivery.TenantInterceptor(),
	)
	grpcServer := googlegrpc.NewServer(googlegrpc.UnaryInterceptor(interceptorChain))
	// NOTE: proto service registration to be added when .proto definitions land.
	_ = grpcServer

	// ─── Outbox Relay ─────────────────────────────────────────────────────────
	relayAdapter := &outboxRelayAdapter{repo: outboxRepository}
	relay := outboxrelay.New(relayAdapter, cfg.KafkaBrokers, nil, logger)
	relay.SetPollInterval(cfg.OutboxPollInterval)
	relay.SetBatchSize(cfg.OutboxBatchSize)

	outboxCtx, cancelOutbox := context.WithCancel(context.Background())
	defer cancelOutbox()
	go relay.Start(outboxCtx)
	if monthly.Ready() {
		go monthly.Start(outboxCtx, time.Hour)
	} else {
		logger.Warn("monthly figures email OFF: set BILLING_URL, ORDER_URL, IDENTITY_TOKEN_URL, REPORTING_CLIENT_ID, REPORTING_CLIENT_SECRET, SMTP_HOST and SMTP_FROM_ADDRESS")
	}

	// ─── Net Listener ─────────────────────────────────────────────────────────
	lis, err := net.Listen("tcp", cfg.GRPCAddr)
	if err != nil {
		logger.Error("failed to open TCP listener", slog.String("addr", cfg.GRPCAddr), slog.String("error", err.Error()))
		os.Exit(1)
	}

	// ─── Start + Graceful Shutdown ────────────────────────────────────────────
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		logger.Info(fmt.Sprintf("gRPC server listening on %s", cfg.GRPCAddr))
		if err := grpcServer.Serve(lis); err != nil {
			logger.Error("gRPC server error", slog.String("error", err.Error()))
		}
	}()

	go func() {
		if err := httpServer.Start(); err != nil && err != http.ErrServerClosed {
			logger.Error("REST HTTP Gateway error", slog.String("error", err.Error()))
		}
	}()

	sig := <-quit
	logger.Info("shutdown signal received", slog.String("signal", sig.String()))

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.GracefulShutdownTimeout)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		logger.Error("HTTP shutdown error", slog.String("error", err.Error()))
	}
	logger.Info("REST HTTP Gateway stopped gracefully")

	grpcServer.GracefulStop()
	logger.Info("gRPC server stopped gracefully")
}

// outboxRelayAdapter adapts the service's outbox repository to the platform outbox relay.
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
			PayloadJSON:   m.Payload,
		}
	}
	return res, nil
}

func (a *outboxRelayAdapter) MarkProcessed(ctx context.Context, id string) error {
	return a.repo.MarkProcessed(ctx, id)
}

func (a *outboxRelayAdapter) MarkFailed(ctx context.Context, id string, reason string) error {
	// Map to reporting's signature which includes maxRetries (using a default of 5)
	return a.repo.MarkFailed(ctx, id, reason, 5)
}
