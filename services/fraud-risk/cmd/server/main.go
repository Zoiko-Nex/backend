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
	"google.golang.org/grpc/health"
	"google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"

	"zoikonex/fraud-risk/internal/config"
	grpcDelivery "zoikonex/fraud-risk/internal/delivery/grpc"
	httpDelivery "zoikonex/fraud-risk/internal/delivery/http"
	"zoikonex/fraud-risk/internal/delivery/kafka"
	risksignalDomain "zoikonex/fraud-risk/internal/domain/risksignal"
	pgstore "zoikonex/fraud-risk/internal/repository/postgres"
	caseUC "zoikonex/fraud-risk/internal/usecase/fraudcase"
	reportUC "zoikonex/fraud-risk/internal/usecase/fraudreport"
	ruleUC "zoikonex/fraud-risk/internal/usecase/fraudrule"
	signalUC "zoikonex/fraud-risk/internal/usecase/risksignal"

	"github.com/zoiko/zoikonex/packages/platform/healthcheck"
	"github.com/zoiko/zoikonex/packages/platform/piivault"
	"github.com/zoiko/zoikonex/packages/platform/telemetry"
	"time"
)

func main() {
	_ = godotenv.Load()

	// Initialize OpenTelemetry (ZN-ADR-012)
	otelCtx, otelCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer otelCancel()
	shutdownTelemetry, err := telemetry.InitTracer(otelCtx, "fraud-risk")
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

	logger := telemetry.SetupLogger("fraud-risk")
	slog.SetDefault(logger)

	cfg := config.Load()
	if err := cfg.Validate(); err != nil {
		logger.Error("invalid configuration", slog.String("error", err.Error()))
		os.Exit(1)
	}
	logger.Info("starting fraud-risk service",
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
	logger.Info("postgres connected successfully")

	// ─── AI Scorer Adapter ───────────────────────────────────────────────────
	var aiScorer risksignalDomain.AIScorer
	if cfg.AIScorerURL != "" {
		aiScorer = httpDelivery.NewScorerClient(cfg.AIScorerURL, cfg.AIScorerTimeout)
		logger.Info("AI Scorer initialized", slog.String("url", cfg.AIScorerURL))
	} else {
		aiScorer = risksignalDomain.UnconfiguredScorer{}
		logger.Warn("AI_SCORER_URL not set: risk signals will be stored UNSCORED for manual review, not scored")
	}

	// ─── Repositories ────────────────────────────────────────────────────────
	txManager := pgstore.NewTxManager(pool)
	caseRepo := pgstore.NewFraudCaseRepository(pool)
	ruleRepo := pgstore.NewFraudRuleRepository(pool)
	signalRepo := pgstore.NewRiskSignalRepository(pool)
	outboxRepo := pgstore.NewOutboxRepository(pool)

	// ─── Use Cases ───────────────────────────────────────────────────────────
	caseUsecase := caseUC.NewFraudCaseUsecase(caseRepo, outboxRepo, txManager)
	ruleUsecase := ruleUC.NewFraudRuleUsecase(ruleRepo, outboxRepo, txManager)
	signalUsecase := signalUC.NewRiskSignalUsecase(signalRepo, caseRepo, outboxRepo, txManager, aiScorer, cfg.AutoEscalationThreshold)

	// ─── Infrastructure Workers (Kafka) ──────────────────────────────────────
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// 1. Transactional Outbox Poller
	poller, err := kafka.NewOutboxPoller(logger, outboxRepo, cfg.KafkaBrokers, cfg.OutboxPollInterval, cfg.OutboxBatchSize)
	if err != nil {
		logger.Error("failed to initialize outbox poller", slog.Any("error", err))
	} else {
		go poller.Start(ctx)
	}

	// 2. Kafka Event Consumer
	if len(cfg.KafkaBrokers) > 0 {
		consumerHandler := kafka.NewConsumerGroupHandler(logger, signalUsecase)
		err := kafka.StartConsumer(ctx, cfg.KafkaBrokers, cfg.KafkaGroupID, cfg.KafkaConsumerTopics, consumerHandler)
		if err != nil {
			logger.Error("failed to start Kafka consumer", slog.Any("error", err))
		}
	} else {
		logger.Warn("Kafka brokers not configured: Consumer disabled (dev mode)")
	}

	// ─── HTTP REST Gateway ───────────────────────────────────────────────────
	jwtVerifier, err := httpDelivery.NewJWTVerifier(cfg.IdentityJWKSURL)
	if err != nil {
		logger.Error("failed to initialize JWT verifier", slog.String("error", err.Error()))
		os.Exit(1)
	}

	var vault reportUC.Vault
	if cfg.Vault.Complete() {
		vault = piivault.New(cfg.Vault, nil)
	} else {
		logger.Warn("public fraud reports OFF: IDENTITY_URL, IDENTITY_TOKEN_URL, PII_CLIENT_ID and PII_CLIENT_SECRET are not all set")
	}
	reports := reportUC.New(pgstore.NewFraudReportRepository(pool), caseUsecase, txManager, vault)
	httpHandler := httpDelivery.NewHTTPHandler(logger, caseUsecase, signalUsecase, ruleUsecase).WithReports(reports, cfg.TrustedProxies)

	// ─── Shared Health Check ──────────────────────────────────────────────────
	healthHandler := healthcheck.New("fraud-risk").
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

	// ─── gRPC Server ─────────────────────────────────────────────────────────
	interceptorChain := grpcDelivery.ChainUnaryInterceptors(
		grpcDelivery.RecoveryInterceptor(logger),
		grpcDelivery.LoggingInterceptor(logger),
		grpcDelivery.TenantInterceptor(),
	)

	grpcServer := googlegrpc.NewServer(
		googlegrpc.UnaryInterceptor(interceptorChain),
	)

	// Standard gRPC health + reflection. Health lets infra (k8s/Envoy) probe the
	// server; reflection lets grpcurl/clients discover services without a proto.
	// Domain RPC services will be registered here once their pb stubs are generated.
	healthSrv := health.NewServer()
	healthSrv.SetServingStatus("", grpc_health_v1.HealthCheckResponse_SERVING)
	healthSrv.SetServingStatus("fraud-risk", grpc_health_v1.HealthCheckResponse_SERVING)
	grpc_health_v1.RegisterHealthServer(grpcServer, healthSrv)
	reflection.Register(grpcServer)

	// ─── Net Listener ────────────────────────────────────────────────────────
	lis, err := net.Listen("tcp", cfg.GRPCAddr)
	if err != nil {
		logger.Error("failed to open TCP listener for gRPC", slog.String("addr", cfg.GRPCAddr), slog.String("error", err.Error()))
		os.Exit(1)
	}

	// ─── Start + Wait ────────────────────────────────────────────────────────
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

	<-ctx.Done()
	logger.Info("shutdown signal received, stopping service")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.GracefulShutdownTimeout)
	defer cancel()

	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		logger.Error("HTTP server shutdown error", slog.String("error", err.Error()))
	}
	grpcServer.GracefulStop()
	logger.Info("fraud-risk service stopped gracefully")
}
