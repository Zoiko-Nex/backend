package postgres

import "context"

type PostgresContextKey string

const (
	// CorrelationIDKey carries the per-request X-Correlation-ID through context.
	CorrelationIDKey PostgresContextKey = "correlation_id"
)

func GetCorrelationID(ctx context.Context) string {
	v, _ := ctx.Value(CorrelationIDKey).(string)
	return v
}
