package grpc

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
)

func ChainUnaryInterceptors(interceptors ...grpc.UnaryServerInterceptor) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		chain := handler
		for i := len(interceptors) - 1; i >= 0; i-- {
			ic := interceptors[i]
			next := chain
			chain = func(ctx context.Context, req any) (any, error) {
				return ic(ctx, req, info, next)
			}
		}
		return chain(ctx, req)
	}
}

func RecoveryInterceptor(logger *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
		defer func() {
			if r := recover(); r != nil {
				logger.ErrorContext(ctx, "gRPC handler panic",
					slog.String("method", info.FullMethod),
					slog.String("panic", fmt.Sprintf("%v", r)),
					slog.String("stack", string(debug.Stack())),
				)
				err = status.Errorf(codes.Internal, "internal server error")
			}
		}()
		return handler(ctx, req)
	}
}

func LoggingInterceptor(logger *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		start := time.Now()
		resp, err := handler(ctx, req)
		dur := time.Since(start)

		attrs := []any{
			slog.String("method", info.FullMethod),
			slog.Duration("duration", dur),
		}
		if err != nil {
			st, _ := status.FromError(err)
			attrs = append(attrs,
				slog.String("grpc_code", st.Code().String()),
				slog.String("error", err.Error()),
			)
			logger.ErrorContext(ctx, "gRPC request failed", attrs...)
		} else {
			logger.InfoContext(ctx, "gRPC request completed", attrs...)
		}
		return resp, err
	}
}

func TenantInterceptor() grpc.UnaryServerInterceptor {
	bypass := map[string]bool{
		"/grpc.health.v1.Health/Check": true,
	}

	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		var tenantID, brandID, correlationID string
		md, ok := metadata.FromIncomingContext(ctx)
		if ok {
			if ids := md.Get("x-tenant-id"); len(ids) > 0 {
				tenantID = ids[0]
			}
			if ids := md.Get("x-brand-id"); len(ids) > 0 {
				brandID = ids[0]
			}
			if ids := md.Get("x-correlation-id"); len(ids) > 0 {
				correlationID = ids[0]
			}
		}

		if tenantID == "" && !bypass[info.FullMethod] {
			return nil, status.Error(codes.InvalidArgument, "missing x-tenant-id metadata")
		}

		newCtx := context.WithValue(ctx, pgstore.TenantIDKey, tenantID)
		newCtx = context.WithValue(newCtx, pgstore.BrandIDKey, brandID)
		newCtx = context.WithValue(newCtx, pgstore.CorrelationIDKey, correlationID)

		return handler(newCtx, req)
	}
}
