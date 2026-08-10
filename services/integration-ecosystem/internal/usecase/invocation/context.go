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
