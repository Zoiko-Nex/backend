package postgres

import "context"

type PostgresContextKey string

const (
	TenantIDKey      PostgresContextKey = "tenant_id"
	BrandIDKey       PostgresContextKey = "brand_id"
	CorrelationIDKey PostgresContextKey = "correlation_id"
)

func GetTenantID(ctx context.Context) string {
	v, _ := ctx.Value(TenantIDKey).(string)
	return v
}

func GetCorrelationID(ctx context.Context) string {
	v, _ := ctx.Value(CorrelationIDKey).(string)
	return v
}

func GetBrandID(ctx context.Context) string {
	v, _ := ctx.Value(BrandIDKey).(string)
	return v
}
