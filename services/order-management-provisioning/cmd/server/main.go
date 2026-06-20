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

	"zoikonex/order-management-provisioning/internal/config"
	grpcDelivery "zoikonex/order-management-provisioning/internal/delivery/grpc"
	"zoikonex/order-management-provisioning/internal/delivery/grpc/pb"
	httpDelivery "zoikonex/order-management-provisioning/internal/delivery/http"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	orderUC "zoikonex/order-management-provisioning/internal/usecase/order"
	provUC "zoikonex/order-management-provisioning/internal/usecase/provisioning"

	"github.com/zoiko/zoikonex/packages/platform/telemetry"
	"time")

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
	orderUsecase := orderUC.NewOrderUsecase(orderRepo, itemRepo, outboxRepo, txManager)
	provUsecase := provUC.NewProvisioningUsecase(provRepo, simRepo, outboxRepo, txManager)

	// ─── HTTP REST Gateway ───────────────────────────────────────────────────
	jwtVerifier, err := httpDelivery.NewJWTVerifier(cfg.IdentityJWKSURL)
	if err != nil {
		logger.Error("failed to initialize JWT verifier", slog.String("error", err.Error()))
		os.Exit(1)
	}

	httpHandler := httpDelivery.NewHTTPHandler(orderUsecase, provUsecase)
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

	pb.RegisterOrderServiceServer(grpcServer, grpcDelivery.NewOrderGRPCServer(orderUsecase, logger))
	pb.RegisterProvisioningServiceServer(grpcServer, grpcDelivery.NewProvisioningGRPCServer(provUsecase, logger))
	pb.RegisterSIMServiceServer(grpcServer, grpcDelivery.NewSIMGRPCServer(provUsecase, logger))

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
