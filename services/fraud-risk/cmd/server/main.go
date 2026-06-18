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

	"zoikonex/fraud-risk/internal/config"
	grpcDelivery "zoikonex/fraud-risk/internal/delivery/grpc"
	httpDelivery "zoikonex/fraud-risk/internal/delivery/http"
	"zoikonex/fraud-risk/internal/delivery/kafka"
	risksignalDomain "zoikonex/fraud-risk/internal/domain/risksignal"
	pgstore "zoikonex/fraud-risk/internal/repository/postgres"
	caseUC "zoikonex/fraud-risk/internal/usecase/fraudcase"
	ruleUC "zoikonex/fraud-risk/internal/usecase/fraudrule"
	signalUC "zoikonex/fraud-risk/internal/usecase/risksignal"
)

func main() {
	_ = godotenv.Load()

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	cfg := config.Load()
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
		aiScorer = risksignalDomain.NewNoOpScorer()
		logger.Warn("AI Scorer bypassed: Using NoOpScorer (dev mode)")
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
	// Producer is nil in dev mode — events are marked processed immediately.
	// In production, inject a concrete Producer backed by sarama/confluent-kafka-go.
	var kafkaProducer kafka.Producer // nil = dev mode
	poller := kafka.NewOutboxPoller(logger, outboxRepo, kafkaProducer, cfg.OutboxPollInterval, cfg.OutboxBatchSize)
	go poller.Start(ctx)

	// 2. Kafka Event Consumer
	// Consumer is nil in dev mode — StartConsumer handles nil gracefully.
	// In production, inject a concrete Consumer backed by sarama/confluent-kafka-go.
	eventHandler := kafka.NewEventHandler(logger, signalUsecase)
	var kafkaConsumer kafka.Consumer // nil = dev mode
	if err := kafka.StartConsumer(ctx, kafkaConsumer, cfg.KafkaConsumerTopics, eventHandler, logger); err != nil {
		logger.Error("failed to start Kafka consumer", slog.Any("error", err))
	}



	// ─── HTTP REST Gateway ───────────────────────────────────────────────────
	jwtVerifier, err := httpDelivery.NewJWTVerifier(cfg.IdentityJWKSURL)
	if err != nil {
		logger.Error("failed to initialize JWT verifier", slog.String("error", err.Error()))
		os.Exit(1)
	}

	httpHandler := httpDelivery.NewHTTPHandler(logger, caseUsecase, signalUsecase, ruleUsecase)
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
