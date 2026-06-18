package grpc

import (
	"context"

	"google.golang.org/grpc/metadata"
)

func TenantIDFromCtx(ctx context.Context) string {
	return extractMD(ctx, "x-tenant-id")
}

func BrandIDFromCtx(ctx context.Context) string {
	return extractMD(ctx, "x-brand-id")
}

func CorrelationIDFromCtx(ctx context.Context) string {
	return extractMD(ctx, "x-correlation-id")
}

func extractMD(ctx context.Context, key string) string {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return ""
	}
	if vals := md.Get(key); len(vals) > 0 {
		return vals[0]
	}
	return ""
}
