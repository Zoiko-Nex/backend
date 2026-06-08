package postgres

import "context"

type contextKey string

const (
	TenantIDKey      contextKey = "tenant_id"
	BrandIDKey       contextKey = "brand_id"
	CorrelationIDKey contextKey = "correlation_id"
)

func GetTenantID(ctx context.Context) string {
	v, _ := ctx.Value(TenantIDKey).(string)
	return v
}

func GetBrandID(ctx context.Context) string {
	v, _ := ctx.Value(BrandIDKey).(string)
	return v
}

func GetCorrelationID(ctx context.Context) string {
	v, _ := ctx.Value(CorrelationIDKey).(string)
	return v
}
