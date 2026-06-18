package grpc

import (
	"context"
	"log/slog"
	"runtime/debug"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"zoikonex/custmr-lfc-kyc/internal/repository/postgres"
)

func ChainUnaryInterceptors(interceptors ...grpc.UnaryServerInterceptor) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
		chain := handler
		for i := len(interceptors) - 1; i >= 0; i-- {
			ic := interceptors[i]
			next := chain
			chain = func(ctx context.Context, req interface{}) (interface{}, error) {
				return ic(ctx, req, info, next)
			}
		}
		return chain(ctx, req)
	}
}

func RecoveryInterceptor(logger *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp interface{}, err error) {
		defer func() {
			if r := recover(); r != nil {
				logger.Error("grpc panic recovered", "method", info.FullMethod, "panic", r, "stack", string(debug.Stack()))
				err = status.Errorf(codes.Internal, "internal server error")
			}
		}()
		return handler(ctx, req)
	}
}

func LoggingInterceptor(logger *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
		start := time.Now()
		resp, err := handler(ctx, req)
		logger.Info("grpc request",
			"method", info.FullMethod,
			"duration_ms", time.Since(start).Milliseconds(),
			"error", err,
		)
		return resp, err
	}
}

// TenantInterceptor extracts X-Tenant-ID, X-Brand-ID, and X-Correlation-ID from
// incoming gRPC metadata and injects them using the **same** postgres context keys
// that GetQueryer / GetTenantID / GetBrandID read. Without this, repository-layer
// tenant scoping is silently bypassed for all gRPC calls.
func TenantInterceptor() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
		md, _ := metadata.FromIncomingContext(ctx)
		if vals := md.Get("x-tenant-id"); len(vals) > 0 {
			ctx = context.WithValue(ctx, postgres.TenantIDKey, vals[0])
		}
		if vals := md.Get("x-brand-id"); len(vals) > 0 {
			ctx = context.WithValue(ctx, postgres.BrandIDKey, vals[0])
		}
		if vals := md.Get("x-correlation-id"); len(vals) > 0 {
			ctx = context.WithValue(ctx, postgres.CorrelationIDKey, vals[0])
		}
		return handler(ctx, req)
	}
}

