package providergateway

import (
	"context"

	"zoikonex/integration-ecosystem/internal/repository/postgres"
)

// tenantFrom reads the tenant from the request context. Kept in one place so the
// gateway never reaches into context keys directly, matching the convention the
// invocation usecase already follows.
func tenantFrom(ctx context.Context) string {
	return postgres.GetTenantID(ctx)
}

// brandFrom reads the caller's brand, set by the same middleware as the tenant.
func brandFrom(ctx context.Context) string {
	return postgres.GetBrandID(ctx)
}
