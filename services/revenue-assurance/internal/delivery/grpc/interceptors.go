package grpc

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pgstore "zoikonex/revenue-assurance/internal/repository/postgres"
)

// RecoveryInterceptor returns a unary server interceptor that recovers from panics.
func RecoveryInterceptor(logger *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
		defer func() {
			if r := recover(); r != nil {
				stack := debug.Stack()
				logger.Error("gRPC handler panic",
					slog.String("method", info.FullMethod),
					slog.String("panic", fmt.Sprintf("%v", r)),
					slog.String("stack", string(stack)),
				)
				err = status.Error(codes.Internal, "internal server error")
			}
		}()
		return handler(ctx, req)
	}
}

// LoggingInterceptor returns a unary server interceptor that logs request metadata.
func LoggingInterceptor(logger *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
		start := time.Now()
		resp, err = handler(ctx, req)
		dur := time.Since(start)

		code := codes.OK
		if err != nil {
			code = status.Code(err)
		}

		attrs := []any{
			slog.String("method", info.FullMethod),
			slog.String("code", code.String()),
			slog.Duration("duration", dur),
			slog.String("tenant_id", TenantIDFromCtx(ctx)),
		}

		if err != nil {
			logger.Warn("gRPC request completed", attrs...)
		} else {
			logger.Info("gRPC request completed", attrs...)
		}

		return resp, err
	}
}

// TenantInterceptor returns a unary server interceptor that injects tenant context.
func TenantInterceptor() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
		tenantID := TenantIDFromCtx(ctx)
		brandID := BrandIDFromCtx(ctx)
		correlationID := CorrelationIDFromCtx(ctx)

		ctx = context.WithValue(ctx, pgstore.TenantIDKey, tenantID)
		ctx = context.WithValue(ctx, pgstore.BrandIDKey, brandID)
		ctx = context.WithValue(ctx, pgstore.CorrelationIDKey, correlationID)

		return handler(ctx, req)
	}
}

// ChainUnaryInterceptors chains multiple unary server interceptors into one.
func ChainUnaryInterceptors(interceptors ...grpc.UnaryServerInterceptor) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		chain := handler
		for i := len(interceptors) - 1; i >= 0; i-- {
			current := interceptors[i]
			next := chain
			chain = func(ctx context.Context, req any) (any, error) {
				return current(ctx, req, info, func(ctx context.Context, req any) (any, error) {
					return next(ctx, req)
				})
			}
		}
		return chain(ctx, req)
	}
}
