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

	"zoikonex/customer-account/internal/repository/postgres"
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

func LoggingInterceptor(logger *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		start := time.Now()
		resp, err := handler(ctx, req)
		dur := time.Since(start)
		if err != nil {
			st, _ := status.FromError(err)
			logger.ErrorContext(ctx, "gRPC request failed",
				slog.String("method", info.FullMethod),
				slog.Duration("duration", dur),
				slog.String("grpc_code", st.Code().String()),
				slog.String("error", err.Error()),
			)
		} else {
			logger.InfoContext(ctx, "gRPC request completed",
				slog.String("method", info.FullMethod),
				slog.Duration("duration", dur),
			)
		}
		return resp, err
	}
}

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

// TenantInterceptor enforces x-tenant-id metadata for every RPC.
func TenantInterceptor() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		md, _ := metadata.FromIncomingContext(ctx)

		tenantID := mdFirst(md, "x-tenant-id")
		brandID := mdFirst(md, "x-brand-id")
		correlationID := mdFirst(md, "x-correlation-id")

		if tenantID == "" {
			return nil, status.Error(codes.InvalidArgument, "missing required x-tenant-id metadata")
		}

		ctx = context.WithValue(ctx, postgres.TenantIDKey, tenantID)
		ctx = context.WithValue(ctx, postgres.BrandIDKey, brandID)
		ctx = context.WithValue(ctx, postgres.CorrelationIDKey, correlationID)

		return handler(ctx, req)
	}
}

func mdFirst(md metadata.MD, key string) string {
	vals := md.Get(key)
	if len(vals) > 0 {
		return vals[0]
	}
	return ""
}
