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
	pgstore "zoikonex/payments/internal/repository/postgres"
	provideradapter "zoikonex/payments/internal/repository/provider"
	paymentUC "zoikonex/payments/internal/usecase/payment"
	refundUC "zoikonex/payments/internal/usecase/refund"
	settlementUC "zoikonex/payments/internal/usecase/settlement"
	webhookUC "zoikonex/payments/internal/usecase/webhook"

	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"
	"github.com/zoiko/zoikonex/packages/platform/tlsconf"

	"github.com/zoiko/zoikonex/packages/platform/telemetry"
	"time")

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

	// ─── Provider gateway (Integration & Ecosystem adapter boundary) ─────────
	// Dev: simulated gateway (no external calls). Production: replace with the
	// integration-ecosystem adapter. ai-build-contract §7.
	gateway := provideradapter.NewSimulatedGateway()
	logger.Info("payment provider gateway: SIMULATED (dev) — replace with integration-ecosystem adapter in prod")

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
		logger.Warn("EVIDENCE_LEDGER_GRPC_ADDR not set — using NoOpClient (dev only)")
	}

	// ─── Use Cases ───────────────────────────────────────────────────────────
	paymentUsecase := paymentUC.NewPaymentUsecase(paymentRepo, outboxRepo, gateway, txManager, evClient)
	refundUsecase := refundUC.NewRefundUsecase(refundRepo, paymentRepo, outboxRepo, gateway, txManager, evClient)
	settlementUsecase := settlementUC.NewSettlementUsecase(settlementRepo, paymentRepo, outboxRepo, txManager, evClient)
	webhookUsecase := webhookUC.NewWebhookUsecase(paymentRepo, outboxRepo, txManager)

	// ─── HTTP REST Gateway ───────────────────────────────────────────────────
	jwtVerifier, err := httpDelivery.NewJWTVerifier(cfg.IdentityJWKSURL)
	if err != nil {
		logger.Error("failed to initialize JWT verifier", slog.String("error", err.Error()))
		os.Exit(1)
	}

	httpHandler := httpDelivery.NewHTTPHandler(logger, paymentUsecase, refundUsecase, settlementUsecase, webhookUsecase, cfg.WebhookSigningSecret)
	httpServer := httpDelivery.NewHTTPServer(cfg, logger, httpHandler, jwtVerifier)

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
