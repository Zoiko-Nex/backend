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
	grpc_health_v1 "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"

	"zoikonex/partner-settlement/internal/config"
	grpcDelivery "zoikonex/partner-settlement/internal/delivery/grpc"
	httpDelivery "zoikonex/partner-settlement/internal/delivery/http"
	pgstore "zoikonex/partner-settlement/internal/repository/postgres"
	costlineUC "zoikonex/partner-settlement/internal/usecase/costline"
	disputeUC "zoikonex/partner-settlement/internal/usecase/dispute"
	evidenceUC "zoikonex/partner-settlement/internal/usecase/evidence"
	settlementrunUC "zoikonex/partner-settlement/internal/usecase/settlementrun"

	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"
	outboxrelay "github.com/zoiko/zoikonex/packages/platform/outboxrelay"
	"zoikonex/partner-settlement/internal/domain/settlementrun"

	"github.com/zoiko/zoikonex/packages/platform/healthcheck"
	"github.com/zoiko/zoikonex/packages/platform/telemetry"
	"time"
)

func main() {
	_ = godotenv.Load()

	// Initialize OpenTelemetry (ZN-ADR-012)
	otelCtx, otelCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer otelCancel()
	shutdownTelemetry, err := telemetry.InitTracer(otelCtx, "partner-settlement")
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

	// ─── Logger ──────────────────────────────────────────────────────────────
	logger := telemetry.SetupLogger("partner-settlement")
	slog.SetDefault(logger)

	// ─── Config ──────────────────────────────────────────────────────────────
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

	costLineRepo := pgstore.NewPartnerCostLineRepository(pool)
	runRepo := pgstore.NewSettlementRunRepository(pool)
	disputeRepo := pgstore.NewSettlementDisputeRepository(pool)
	outboxRepo := pgstore.NewOutboxRepository(pool)

	// ─── Idempotency Store ───────────────────────────────────────────────────
	idempotencyRepo := pgstore.NewIdempotencyRepository(pool)

	// ─── Evidence Ledger ─────────────────────────────────────────────────────
	// Not fatal when unset: the deploy does not ship the compose file, so a VM
	// whose copy lacks the address must still boot (backend #116). Every
	// settlement action is then refused with 503 EVIDENCE_UNAVAILABLE.
	var evClient evidenceclient.Client
	if cfg.EvidenceLedgerGRPCAddr != "" {
		c, conn, err := evidenceclient.Dial(cfg.EvidenceLedgerGRPCAddr)
		if err != nil {
			logger.Error("failed to connect to evidence ledger", slog.String("error", err.Error()))
			os.Exit(1)
		}
		defer conn.Close()
		evClient = c
	} else {
		logger.Error("EVIDENCE_LEDGER_GRPC_ADDR not set: every settlement action will be refused; set it to evidence-ledger:50056")
	}
	recorder := evidenceUC.NewRecorder(evClient, pgstore.NewEvidenceIDRepository(pool))

	// ─── Use Cases ───────────────────────────────────────────────────────────
	costlineUsecase := costlineUC.NewCostLineUsecase(costLineRepo, outboxRepo, txManager, recorder)
	settlementRunUsecase := settlementrunUC.NewSettlementRunUsecase(runRepo, outboxRepo, costLineRepo, txManager, recorder)
	disputeUsecase := disputeUC.NewDisputeUsecase(disputeRepo, outboxRepo, txManager, recorder)

	// ─── HTTP REST Gateway ───────────────────────────────────────────────────
	jwtVerifier, err := httpDelivery.NewJWTVerifier(cfg.IdentityJWKSURL)
	if err != nil {
		logger.Error("failed to initialize JWT verifier", slog.String("error", err.Error()))
		os.Exit(1)
	}

	httpHandler := httpDelivery.NewHTTPHandler(
		logger,
		costlineUsecase,
		settlementRunUsecase,
		disputeUsecase,
		idempotencyRepo,
		cfg.EvidenceLedgerURL,
		cfg.JurisdictionPolicyURL,
	)

	// ─── Shared Health Check ──────────────────────────────────────────────────
	healthHandler := healthcheck.New("partner-settlement").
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

	// NOTE: gRPC service registration will be added when proto definitions
	// are generated. The gRPC server is wired and ready.
	healthSrv := health.NewServer()
	healthSrv.SetServingStatus("", grpc_health_v1.HealthCheckResponse_SERVING)
	healthSrv.SetServingStatus("partner-settlement", grpc_health_v1.HealthCheckResponse_SERVING)
	grpc_health_v1.RegisterHealthServer(grpcServer, healthSrv)
	reflection.Register(grpcServer)

	// ─── Outbox Relay ─────────────────────────────────────────────────────────
	relayAdapter := &outboxRelayAdapter{repo: outboxRepo, pool: pool}
	relay := outboxrelay.New(relayAdapter, cfg.KafkaBrokers, nil, logger)
	relay.SetPollInterval(cfg.OutboxPollInterval)
	relay.SetBatchSize(cfg.OutboxBatchSize)

	outboxCtx, cancelOutbox := context.WithCancel(context.Background())
	defer cancelOutbox()
	go relay.Start(outboxCtx)

	// ─── Net Listener ─────────────────────────────────────────────────────────
	lis, err := net.Listen("tcp", cfg.GRPCAddr)
	if err != nil {
		logger.Error("failed to open TCP listener",
			slog.String("addr", cfg.GRPCAddr),
			slog.String("error", err.Error()),
		)
		os.Exit(1)
	}

	// ─── Start + Graceful Shutdown ────────────────────────────────────────────
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		logger.Info(fmt.Sprintf("gRPC server listening on %s", cfg.GRPCAddr))
		if err := grpcServer.Serve(lis); err != nil {
			logger.Error("gRPC server terminated with error", slog.String("error", err.Error()))
		}
	}()

	go func() {
		if err := httpServer.Start(); err != nil {
			logger.Error("REST HTTP Gateway terminated with error", slog.String("error", err.Error()))
		}
	}()

	sig := <-quit
	logger.Info("shutdown signal received", slog.String("signal", sig.String()))

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.GracefulShutdownTimeout)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		logger.Error("REST HTTP Gateway shutdown error", slog.String("error", err.Error()))
	}
	logger.Info("REST HTTP Gateway stopped gracefully")

	grpcServer.GracefulStop()
	logger.Info("gRPC server stopped gracefully")
}

// outboxRelayAdapter adapts the service's outbox repository to the platform outbox relay.
type outboxRelayAdapter struct {
	repo settlementrun.OutboxRepository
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

// MarkFailed parks an event the relay could not publish.
//
// The table is settlement.outbox. This read partner.outbox, a schema that does
// not exist in any migration, so every attempt to park a failed event errored
// with an undefined-table and the row stayed PENDING — the same unbounded retry
// loop integration-ecosystem hit via its check constraint. The reason was also
// discarded despite last_error existing on the table since 000001.
func (a *outboxRelayAdapter) MarkFailed(ctx context.Context, id string, reason string) error {
	_, err := a.pool.Exec(ctx, `
		UPDATE settlement.outbox
		   SET status      = 'FAILED',
		       last_error  = $2,
		       retry_count = retry_count + 1
		 WHERE id = $1::uuid`, id, reason)
	return err
}
