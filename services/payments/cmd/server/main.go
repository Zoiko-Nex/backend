package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
	googlegrpc "google.golang.org/grpc"

	"zoikonex/payments/internal/config"
	grpcDelivery "zoikonex/payments/internal/delivery/grpc"
	"zoikonex/payments/internal/delivery/grpc/pb"
	httpDelivery "zoikonex/payments/internal/delivery/http"
	providerdomain "zoikonex/payments/internal/domain/provider"
	pgstore "zoikonex/payments/internal/repository/postgres"
	provideradapter "zoikonex/payments/internal/repository/provider"
	paymentUC "zoikonex/payments/internal/usecase/payment"
	refundUC "zoikonex/payments/internal/usecase/refund"
	settlementUC "zoikonex/payments/internal/usecase/settlement"
	webhookUC "zoikonex/payments/internal/usecase/webhook"

	"zoikonex/payments/internal/domain/outbox"

	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"
	"github.com/zoiko/zoikonex/packages/platform/idempotency"
	"github.com/zoiko/zoikonex/packages/platform/outboxrelay"
	"github.com/zoiko/zoikonex/packages/platform/tlsconf"

	"github.com/zoiko/zoikonex/packages/platform/healthcheck"
	"github.com/zoiko/zoikonex/packages/platform/telemetry"
	"time"
)

func main() {
	_ = godotenv.Load()

	// Initialize OpenTelemetry (ZN-ADR-012)
	otelCtx, otelCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer otelCancel()
	shutdownTelemetry, err := telemetry.InitTracer(otelCtx, "payments")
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

	logger := telemetry.SetupLogger("payments")
	slog.SetDefault(logger)

	cfg := config.Load()
	if err := cfg.Validate(); err != nil {
		logger.Error("invalid configuration", slog.String("error", err.Error()))
		os.Exit(1)
	}
	logger.Info("starting payments service",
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
	paymentRepo := pgstore.NewPaymentRepository(pool)
	refundRepo := pgstore.NewRefundRepository(pool)
	settlementRepo := pgstore.NewSettlementRepository(pool)
	outboxRepo := pgstore.NewOutboxRepository(pool)
	idemStore := pgstore.NewIdempotencyStore(pool)

	// ─── Provider gateway (Integration & Ecosystem adapter boundary) ─────────
	// The real gateway is the integration-ecosystem adapter (Stripe/Adyen/MoMo),
	// which is not built yet. There is no simulated gateway: until the adapter
	// exists, payments boots with UnconfiguredGateway, so health checks and reads
	// keep working while every authorise, capture and refund is refused with
	// PAYMENT_GATEWAY_NOT_CONFIGURED. No payment is ever reported as approved
	// without a real provider (backend #107).
	if cfg.ProviderGatewayGRPCAddr != "" {
		logger.Error("PROVIDER_GATEWAY_GRPC_ADDR is set but the integration-ecosystem gateway adapter is not implemented yet; payments will be refused",
			slog.String("provider_gateway_grpc_addr", cfg.ProviderGatewayGRPCAddr))
	}
	if cfg.SimulatedGatewayRequested {
		logger.Warn("PAYMENTS_ALLOW_SIMULATED_GATEWAY is set but the simulated gateway was removed; ignoring it")
	}
	var gateway providerdomain.Gateway = provideradapter.NewUnconfiguredGateway()
	logger.Warn("payment provider gateway: NOT CONFIGURED; authorise, capture and refund requests will be refused")

	// ─── Evidence Ledger gRPC Client (Stream 5 & Stream 6) ─────────────────────
	var evClient evidenceclient.Client
	if cfg.EvidenceLedgerGRPCAddr != "" {
		creds, err := tlsconf.EnvClientConfig()
		if err != nil {
			logger.Error("failed to load gRPC client TLS credentials", slog.String("error", err.Error()))
			os.Exit(1)
		}
		conn, err := googlegrpc.NewClient(cfg.EvidenceLedgerGRPCAddr, googlegrpc.WithTransportCredentials(creds))
		if err != nil {
			logger.Error("failed to connect to evidence ledger gRPC server", slog.String("error", err.Error()))
			os.Exit(1)
		}
		evClient = evidenceclient.NewGRPCClient(conn)
		logger.Info("evidence ledger gRPC client initialized", slog.String("addr", cfg.EvidenceLedgerGRPCAddr))
	} else {
		evClient = &evidenceclient.NoOpClient{}
		// Not fatal: the deploy does not ship the compose file, so a VM whose
		// copy lacks the address must still boot (backend #116). Logged as an
		// error so the missing evidence is visible.
		logger.Error("EVIDENCE_LEDGER_GRPC_ADDR not set: payment evidence is NOT being recorded; set it to evidence-ledger:50056 in the VM compose")
	}

	// ─── Use Cases ───────────────────────────────────────────────────────────
	paymentUsecase := paymentUC.NewPaymentUsecase(paymentRepo, outboxRepo, gateway, txManager, evClient)
	refundUsecase := refundUC.NewRefundUsecase(refundRepo, paymentRepo, outboxRepo, gateway, txManager, evClient)
	settlementUsecase := settlementUC.NewSettlementUsecase(settlementRepo, paymentRepo, outboxRepo, txManager, evClient)
	webhookUsecase := webhookUC.NewWebhookUsecase(paymentRepo, outboxRepo, txManager, evClient)

	// ─── HTTP REST Gateway ───────────────────────────────────────────────────
	jwtVerifier, err := httpDelivery.NewJWTVerifier(cfg.IdentityJWKSURL)
	if err != nil {
		logger.Error("failed to initialize JWT verifier", slog.String("error", err.Error()))
		os.Exit(1)
	}

	httpHandler := httpDelivery.NewHTTPHandler(logger, paymentUsecase, refundUsecase, settlementUsecase, webhookUsecase, cfg.WebhookSigningSecret)

	// ─── Shared Health Check ──────────────────────────────────────────────────
	healthHandler := healthcheck.New("payments").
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

	httpServer := httpDelivery.NewHTTPServer(cfg, logger, httpHandler, jwtVerifier, healthHandler, idemStore)

	// ─── gRPC Server ─────────────────────────────────────────────────────────
	interceptorChain := grpcDelivery.ChainUnaryInterceptors(
		grpcDelivery.RecoveryInterceptor(logger),
		grpcDelivery.LoggingInterceptor(logger),
		grpcDelivery.TenantInterceptor(),
	)
	grpcServer := googlegrpc.NewServer(
		googlegrpc.UnaryInterceptor(interceptorChain),
	)

	// ─── Service Registration ─────────────────────────────────────────────────
	pb.RegisterPaymentsServiceServer(grpcServer, grpcDelivery.NewPaymentServer(paymentUsecase, refundUsecase, settlementUsecase))

	// ─── Outbox Relay ─────────────────────────────────────────────────────────
	relayAdapter := &outboxRelayAdapter{repo: outboxRepo, pool: pool}
	relay := outboxrelay.New(relayAdapter, cfg.KafkaBrokers, nil, logger)
	relay.SetPollInterval(cfg.OutboxPollInterval)
	relay.SetBatchSize(cfg.OutboxBatchSize)

	outboxCtx, cancelOutbox := context.WithCancel(context.Background())
	defer cancelOutbox()
	go relay.Start(outboxCtx)

	// Prune completed idempotency keys older than the retention window so the
	// table does not grow unbounded (the retry window is far shorter than 72h).
	idemSweeper := idempotency.NewSweeper(idemStore, 72*time.Hour, time.Hour, logger)
	go idemSweeper.Run(outboxCtx)

	lis, err := net.Listen("tcp", cfg.GRPCAddr)
	if err != nil {
		logger.Error("failed to open TCP listener for gRPC", slog.String("addr", cfg.GRPCAddr), slog.String("error", err.Error()))
		os.Exit(1)
	}

	// ─── Start + Graceful Shutdown ────────────────────────────────────────────
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		logger.Info(fmt.Sprintf("gRPC server listening on %s", cfg.GRPCAddr))
		if err := grpcServer.Serve(lis); err != nil {
			logger.Error("gRPC server terminated", slog.String("error", err.Error()))
		}
	}()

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
	grpcServer.GracefulStop()
	logger.Info("payments service stopped gracefully")
}

// outboxRelayAdapter adapts the service's outbox repository to the platform outbox relay.
type outboxRelayAdapter struct {
	repo outbox.Repository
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
	_, err := a.pool.Exec(ctx, `UPDATE payments.outbox SET status = 'FAILED' WHERE id = $1::uuid`, id)
	return err
}
