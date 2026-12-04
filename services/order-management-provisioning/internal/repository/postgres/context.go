package postgres

import "context"

type contextKey string

const (
	TenantIDKey      contextKey = "tenant_id"
	BrandIDKey       contextKey = "brand_id"
	CorrelationIDKey contextKey = "correlation_id"
	// ActorIDKey carries the verified JWT subject ("sub") of the caller. The
	// transport layers set it from the verified token, never from a header or
	// body, and the usecases record it as created_by/updated_by.
	ActorIDKey contextKey = "actor_id"
)

// WithActorID returns ctx carrying actorID as the acting subject.
func WithActorID(ctx context.Context, actorID string) context.Context {
	return context.WithValue(ctx, ActorIDKey, actorID)
}

// GetActorID returns the verified subject bound to ctx, or "" when none is.
func GetActorID(ctx context.Context) string {
	v, _ := ctx.Value(ActorIDKey).(string)
	return v
}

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
