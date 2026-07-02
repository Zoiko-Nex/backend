package main

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
	"google.golang.org/grpc"

	"zoikonex/custmr-lfc-kyc/internal/config"
	delivgrpc "zoikonex/custmr-lfc-kyc/internal/delivery/grpc"
	"zoikonex/custmr-lfc-kyc/internal/delivery/grpc/pb"
	delivhttp "zoikonex/custmr-lfc-kyc/internal/delivery/http"
	"zoikonex/custmr-lfc-kyc/internal/domain/outbox"
	pgrepo "zoikonex/custmr-lfc-kyc/internal/repository/postgres"
	uckyc "zoikonex/custmr-lfc-kyc/internal/usecase/kyc"

	"fmt"
	"github.com/zoiko/zoikonex/packages/platform/healthcheck"
	"github.com/zoiko/zoikonex/packages/platform/outboxrelay"
	"github.com/zoiko/zoikonex/packages/platform/telemetry"
	"time"
)

func main() {
	_ = godotenv.Load()

	// Initialize OpenTelemetry (ZN-ADR-012)
	otelCtx, otelCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer otelCancel()
	shutdownTelemetry, err := telemetry.InitTracer(otelCtx, "custmr-lfc-kyc")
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

	logger := telemetry.SetupLogger("custmr-lfc-kyc")
	slog.SetDefault(logger)

	cfg := config.Load()
	if err := cfg.Validate(); err != nil {
		logger.Error("invalid configuration", slog.String("error", err.Error()))
		os.Exit(1)
	}

	pool, err := pgxpool.New(context.Background(), cfg.PostgresDSN)
	if err != nil {
		logger.Error("failed to connect to postgres", "error", err)
		os.Exit(1)
	}
	defer pool.Close()

	if err := pool.Ping(context.Background()); err != nil {
		logger.Error("postgres ping failed", "error", err)
		os.Exit(1)
	}

	// Repositories
	kycRepo := pgrepo.NewKYCRepository(pool)
	docRepo := pgrepo.NewDocumentRepository(pool)
	lcRepo := pgrepo.NewLifecycleRepository(pool)
	outboxRepo := pgrepo.NewOutboxRepository(pool)
	txMgr := pgrepo.NewTxManager(pool)

	// Usecases
	kycUC := uckyc.NewKYCUsecase(kycRepo, docRepo, lcRepo, outboxRepo, txMgr)

	// HTTP — RS256 JWT verifier federates against identity-tenancy's JWKS.
	verifier, err := delivhttp.NewJWTVerifier(cfg.IdentityJWKSURL)
	if err != nil {
		logger.Error("failed to build JWT verifier", "error", err)
		os.Exit(1)
	}
	if cfg.IdentityJWKSURL == "" {
		logger.Warn("IDENTITY_JWKS_URL not set — using a local dev signing key; identity-tenancy tokens will NOT verify")
	}
	httpHandler := delivhttp.NewHTTPHandler(kycUC)

	// ─── Shared Health Check ──────────────────────────────────────────────────
	healthHandler := healthcheck.New("custmr-lfc-kyc").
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

	httpServer := delivhttp.NewHTTPServer(cfg.HTTPAddr, cfg.AllowedOrigins, httpHandler, verifier, logger, healthHandler)

	// gRPC
	interceptor := delivgrpc.ChainUnaryInterceptors(
		delivgrpc.RecoveryInterceptor(logger),
		delivgrpc.LoggingInterceptor(logger),
		delivgrpc.TenantInterceptor(),
	)
	grpcServer := grpc.NewServer(grpc.UnaryInterceptor(interceptor))
	pb.RegisterKYCCaseServiceServer(grpcServer, delivgrpc.NewKYCCaseGRPCServer(kycUC, logger))
	pb.RegisterDocumentServiceServer(grpcServer, delivgrpc.NewDocumentGRPCServer(kycUC, logger))
	pb.RegisterLifecycleServiceServer(grpcServer, delivgrpc.NewLifecycleGRPCServer(kycUC, logger))

	// ─── Outbox Relay ─────────────────────────────────────────────────────────
	relayAdapter := &outboxRelayAdapter{repo: outboxRepo, pool: pool}
	relay := outboxrelay.New(relayAdapter, cfg.KafkaBrokers, nil, logger)
	relay.SetPollInterval(cfg.OutboxPollInterval)
	relay.SetBatchSize(cfg.OutboxBatchSize)

	outboxCtx, cancelOutbox := context.WithCancel(context.Background())
	defer cancelOutbox()
	go relay.Start(outboxCtx)

	lis, err := net.Listen("tcp", cfg.GRPCAddr)
	if err != nil {
		logger.Error("failed to listen for grpc", "error", err)
		os.Exit(1)
	}

	go func() {
		logger.Info("gRPC server starting", "addr", cfg.GRPCAddr)
		if err := grpcServer.Serve(lis); err != nil {
			logger.Error("gRPC server error", "error", err)
		}
	}()

	go func() {
		logger.Info("HTTP server starting", "addr", cfg.HTTPAddr)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("HTTP server error", "error", err)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	logger.Info("shutting down custmr-lfc-kyc service")
	grpcServer.GracefulStop()
	ctx, cancel := context.WithTimeout(context.Background(), cfg.GracefulShutdownTimeout)
	defer cancel()
	if err := httpServer.Shutdown(ctx); err != nil {
		logger.Error("HTTP shutdown error", "error", err)
	}
	logger.Info("service stopped")
}

// outboxRelayAdapter adapts the service's outbox repository to the platform outbox relay.
type outboxRelayAdapter struct {
	repo outbox.OutboxRepository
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
	_, err := a.pool.Exec(ctx, `UPDATE kyc.outbox SET status = 'FAILED' WHERE id = $1::uuid`, id)
	return err
}
