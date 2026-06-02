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
)

// ChainUnaryInterceptors combines multiple unary server interceptors into one.
// Interceptors are applied in the order they are provided (first = outermost).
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

// LoggingInterceptor logs the full method name, duration, and any error for
// every incoming unary RPC. Uses the structured slog package.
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

// RecoveryInterceptor catches panics in gRPC handlers and converts them to
// INTERNAL gRPC status errors so the server stays alive.
func RecoveryInterceptor(logger *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
		defer func() {
			if r := recover(); r != nil {
				stack := debug.Stack()
				logger.ErrorContext(ctx, "gRPC handler panic",
					slog.String("method", info.FullMethod),
					slog.String("panic", fmt.Sprintf("%v", r)),
					slog.String("stack", string(stack)),
				)
				err = status.Errorf(codes.Internal, "internal server error")
			}
		}()
		return handler(ctx, req)
	}
}

// TenantInterceptor enforces that the x-tenant-id metadata header is present
// for every inbound RPC. Bypasses the check for health-check methods.
func TenantInterceptor() grpc.UnaryServerInterceptor {
	// These methods do not require a tenant context (e.g. internal probes).
	bypass := map[string]bool{
		"/grpc.health.v1.Health/Check": true,
	}

	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if bypass[info.FullMethod] {
			return handler(ctx, req)
		}

		_, err := ExtractContextInfo(ctx)
		if err != nil {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}

		return handler(ctx, req)
	}
}
