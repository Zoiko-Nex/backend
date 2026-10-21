package invocation

import (
	"context"

	"zoikonex/integration-ecosystem/internal/repository/postgres"
)

// correlationFrom reads the request correlation id so it can be propagated to
// the provider and stored on the ledger row. Keeping it in one place means the
// gateway never reaches into context keys directly.
func correlationFrom(ctx context.Context) string {
	return postgres.GetCorrelationID(ctx)
}

type uatKey struct{}

// withUAT marks a call as UAT, so the ledger row records it.
func withUAT(ctx context.Context, uat bool) context.Context {
	return context.WithValue(ctx, uatKey{}, uat)
}

// isUAT reports whether the call runs as UAT on production.
func isUAT(ctx context.Context) bool {
	v, _ := ctx.Value(uatKey{}).(bool)
	return v
}
