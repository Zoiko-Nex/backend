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
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/worker"
	googlegrpc "google.golang.org/grpc"

	"zoikonex/order-management-provisioning/internal/config"
	"zoikonex/order-management-provisioning/internal/customeraccount"
	grpcDelivery "zoikonex/order-management-provisioning/internal/delivery/grpc"
	"zoikonex/order-management-provisioning/internal/delivery/grpc/pb"
	httpDelivery "zoikonex/order-management-provisioning/internal/delivery/http"
	"zoikonex/order-management-provisioning/internal/domain/outbox"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	orderUC "zoikonex/order-management-provisioning/internal/usecase/order"
	provUC "zoikonex/order-management-provisioning/internal/usecase/provisioning"
	"zoikonex/order-management-provisioning/internal/workflow"

	"github.com/zoiko/zoikonex/packages/platform/healthcheck"
	"github.com/zoiko/zoikonex/packages/platform/idempotency"
	"github.com/zoiko/zoikonex/packages/platform/outboxrelay"
	"github.com/zoiko/zoikonex/packages/platform/telemetry"
	"time"
)

func main() {
	_ = godotenv.Load()

	// Initialize OpenTelemetry (ZN-ADR-012)
	otelCtx, otelCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer otelCancel()
	shutdownTelemetry, err := telemetry.InitTracer(otelCtx, "order-management-provisioning")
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

	logger := telemetry.SetupLogger("order-management-provisioning")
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

	orderRepo := pgstore.NewOrderRepository(pool)
	itemRepo := pgstore.NewOrderItemRepository(pool)
	provRepo := pgstore.NewProvisioningRepository(pool)
	simRepo := pgstore.NewSIMRepository(pool)
	outboxRepo := pgstore.NewOutboxRepository(pool)

	// ─── Use Cases ───────────────────────────────────────────────────────────
	ownershipClient := customeraccount.NewHTTPClient(cfg.CustomerAccountURL, nil)
	orderUsecase := orderUC.NewOrderUsecase(orderRepo, itemRepo, outboxRepo, txManager, ownershipClient)
	provUsecase := provUC.NewProvisioningUsecase(provRepo, simRepo, outboxRepo, txManager, orderRepo)

	// ─── HTTP REST Gateway ───────────────────────────────────────────────────
	jwtVerifier, err := httpDelivery.NewJWTVerifier(cfg.IdentityJWKSURL)
	if err != nil {
		logger.Error("failed to initialize JWT verifier", slog.String("error", err.Error()))
		os.Exit(1)
	}

	httpHandler := httpDelivery.NewHTTPHandler(orderUsecase, provUsecase)

	// ─── Idempotency store (P1-4) ─────────────────────────────────────────────
	idemStore := pgstore.NewIdempotencyStore(pool)

	// ─── Shared Health Check ──────────────────────────────────────────────────
	healthHandler := healthcheck.New("order-management-provisioning").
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
		// The tenant comes from the same identity-tenancy JWT verification and
		// "order" scope rule as the HTTP chain, never from bare x-tenant-id
		// metadata. A call without a valid bearer token is refused.
		grpcDelivery.TenantInterceptor(
			func(_ context.Context, token, headerTenant, headerBrand string) (string, string, error) {
				return httpDelivery.AuthenticateBearer(jwtVerifier, token, "order", headerTenant, headerBrand)
			},
			func(_ context.Context, token string) (string, error) {
				claims, err := jwtVerifier.VerifyToken(token)
				if err != nil {
					return "", err
				}
				return claims.TenantID, nil
			},
		),
	)

	grpcServer := googlegrpc.NewServer(
		googlegrpc.UnaryInterceptor(interceptorChain),
	)

	pb.RegisterOrderServiceServer(grpcServer, grpcDelivery.NewOrderGRPCServer(orderUsecase, logger))
	pb.RegisterProvisioningServiceServer(grpcServer, grpcDelivery.NewProvisioningGRPCServer(provUsecase, logger))
	pb.RegisterSIMServiceServer(grpcServer, grpcDelivery.NewSIMGRPCServer(provUsecase, logger))

	// ─── Temporal Worker (Order Saga) ────────────────────────────────────────
	// Temporal is optional in dev: if the server is unreachable we log a warning
	// and continue serving HTTP/gRPC without the saga worker.
	if temporalClient, err := client.Dial(client.Options{HostPort: cfg.TemporalHostPort}); err != nil {
		logger.Warn("temporal unavailable, order saga worker disabled",
			slog.String("hostport", cfg.TemporalHostPort),
			slog.String("error", err.Error()),
		)
	} else {
		defer temporalClient.Close()

		saga := worker.New(temporalClient, cfg.TemporalTaskQueue, worker.Options{})
		saga.RegisterWorkflow(workflow.OrderFulfilmentSaga)
		saga.RegisterActivity(&workflow.Activities{})

		if err := saga.Start(); err != nil {
			logger.Error("failed to start temporal worker", slog.String("error", err.Error()))
		} else {
			logger.Info("temporal worker started",
				slog.String("hostport", cfg.TemporalHostPort),
				slog.String("task_queue", cfg.TemporalTaskQueue),
			)
			defer saga.Stop()
		}
	}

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

	// ─── Net Listener ────────────────────────────────────────────────────────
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
	logger.Info("order-management-provisioning service stopped gracefully")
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
	_, err := a.pool.Exec(ctx, `UPDATE ordering.outbox SET status = 'FAILED' WHERE outbox_id = $1::uuid`, id)
	return err
}
