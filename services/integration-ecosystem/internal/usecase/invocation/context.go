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

type dispatchKey struct{}

// withDispatchFlag lets Invoke learn whether the call reached the provider:
// only a call that may have been delivered must be replayed rather than re-run.
func withDispatchFlag(ctx context.Context, sent *bool) context.Context {
	return context.WithValue(ctx, dispatchKey{}, sent)
}

// markDispatched records that a request is about to leave for the provider.
func markDispatched(ctx context.Context) {
	if sent, ok := ctx.Value(dispatchKey{}).(*bool); ok {
		*sent = true
	}
}

type canonicalDispatchKey struct{}

// WithCanonicalDispatch marks a call as made by the canonical provider
// gateway, which applies its own write gate, input validation and mandatory
// idempotency key before dispatching. An operation a provider's DispatchPolicy
// reserves for that gateway is refused on any call not marked this way, such
// as one from the raw POST /v1/connectors/{id}/invoke route.
func WithCanonicalDispatch(ctx context.Context) context.Context {
	return context.WithValue(ctx, canonicalDispatchKey{}, true)
}

// isCanonicalDispatch reports whether the canonical gateway made the call.
func isCanonicalDispatch(ctx context.Context) bool {
	v, _ := ctx.Value(canonicalDispatchKey{}).(bool)
	return v
}
