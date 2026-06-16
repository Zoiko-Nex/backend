package grpc

import (
	"context"

	"google.golang.org/grpc/metadata"
)

type metadataKey string

const (
	tenantIDKey      metadataKey = "x-tenant-id"
	brandIDKey       metadataKey = "x-brand-id"
	correlationIDKey metadataKey = "x-correlation-id"
)

// TenantIDFromCtx extracts the tenant ID from the gRPC metadata.
func TenantIDFromCtx(ctx context.Context) string {
	return extractMetadata(ctx, string(tenantIDKey))
}

// BrandIDFromCtx extracts the brand ID from the gRPC metadata.
func BrandIDFromCtx(ctx context.Context) string {
	return extractMetadata(ctx, string(brandIDKey))
}

// CorrelationIDFromCtx extracts the correlation ID from the gRPC metadata.
func CorrelationIDFromCtx(ctx context.Context) string {
	return extractMetadata(ctx, string(correlationIDKey))
}

func extractMetadata(ctx context.Context, key string) string {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return ""
	}
	values := md.Get(key)
	if len(values) == 0 {
		return ""
	}
	return values[0]
}
