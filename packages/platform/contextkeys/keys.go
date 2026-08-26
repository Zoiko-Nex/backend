// Package contextkeys defines typed context keys for ZoikoNex request context propagation.
//
// All services must extract and validate these keys from incoming request headers
// before any business logic executes, as required by the AI Build Contract and
// ZN-ADR-007 (tenancy isolation).
//
// Usage:
//
//	tenantID, ok := contextkeys.TenantID(ctx)
//	if !ok {
//	    return ErrMissingTenantID
//	}
package contextkeys

import "context"

// contextKey is an unexported type to prevent collisions with other packages
// using the same context key values.
type contextKey int

const (
	keyTenantID contextKey = iota
	keyBrandID
	keyCorrelationID
	keyCausationID
	keyTraceID
	keyJurisdictionCode
	keyDataResidencyRegion
	keyIdempotencyKey
	keyActorID   // authenticated user or service account ID
	keyActorType // "USER", "SERVICE_ACCOUNT", "SYSTEM"
	keyBearerToken
)

// WithTenantID returns a new context with the tenant ID value set.
func WithTenantID(ctx context.Context, tenantID string) context.Context {
	return context.WithValue(ctx, keyTenantID, tenantID)
}

// TenantID retrieves the tenant ID from the context.
// Returns the value and true if present, or ("", false) if absent.
func TenantID(ctx context.Context) (string, bool) {
	v, ok := ctx.Value(keyTenantID).(string)
	return v, ok && v != ""
}

// MustTenantID retrieves the tenant ID from the context, panicking if absent.
// Use only in internal helpers where the caller has already validated the context.
func MustTenantID(ctx context.Context) string {
	v, ok := TenantID(ctx)
	if !ok {
		panic("contextkeys: tenant_id missing from context")
	}
	return v
}

// WithBrandID returns a new context with the brand ID value set.
func WithBrandID(ctx context.Context, brandID string) context.Context {
	return context.WithValue(ctx, keyBrandID, brandID)
}

// BrandID retrieves the brand ID from the context.
func BrandID(ctx context.Context) (string, bool) {
	v, ok := ctx.Value(keyBrandID).(string)
	return v, ok && v != ""
}

// WithCorrelationID returns a new context with the correlation ID set.
func WithCorrelationID(ctx context.Context, correlationID string) context.Context {
	return context.WithValue(ctx, keyCorrelationID, correlationID)
}

// CorrelationID retrieves the correlation ID from the context.
func CorrelationID(ctx context.Context) (string, bool) {
	v, ok := ctx.Value(keyCorrelationID).(string)
	return v, ok && v != ""
}

// WithCausationID returns a new context with the causation ID set.
func WithCausationID(ctx context.Context, causationID string) context.Context {
	return context.WithValue(ctx, keyCausationID, causationID)
}

// CausationID retrieves the causation ID from the context.
func CausationID(ctx context.Context) (string, bool) {
	v, ok := ctx.Value(keyCausationID).(string)
	return v, ok && v != ""
}

// WithTraceID returns a new context with the OpenTelemetry trace ID set.
func WithTraceID(ctx context.Context, traceID string) context.Context {
	return context.WithValue(ctx, keyTraceID, traceID)
}

// TraceID retrieves the trace ID from the context.
func TraceID(ctx context.Context) (string, bool) {
	v, ok := ctx.Value(keyTraceID).(string)
	return v, ok && v != ""
}

// WithJurisdictionCode returns a new context with the jurisdiction code set.
func WithJurisdictionCode(ctx context.Context, code string) context.Context {
	return context.WithValue(ctx, keyJurisdictionCode, code)
}

// JurisdictionCode retrieves the jurisdiction code from the context.
func JurisdictionCode(ctx context.Context) (string, bool) {
	v, ok := ctx.Value(keyJurisdictionCode).(string)
	return v, ok && v != ""
}

// WithDataResidencyRegion returns a new context with the data residency region set.
func WithDataResidencyRegion(ctx context.Context, region string) context.Context {
	return context.WithValue(ctx, keyDataResidencyRegion, region)
}

// DataResidencyRegion retrieves the data residency region from the context.
func DataResidencyRegion(ctx context.Context) (string, bool) {
	v, ok := ctx.Value(keyDataResidencyRegion).(string)
	return v, ok && v != ""
}

// WithIdempotencyKey returns a new context with the idempotency key set.
func WithIdempotencyKey(ctx context.Context, key string) context.Context {
	return context.WithValue(ctx, keyIdempotencyKey, key)
}

// IdempotencyKey retrieves the idempotency key from the context.
func IdempotencyKey(ctx context.Context) (string, bool) {
	v, ok := ctx.Value(keyIdempotencyKey).(string)
	return v, ok && v != ""
}

// WithActor sets the authenticated actor ID and type on the context.
func WithActor(ctx context.Context, actorID, actorType string) context.Context {
	ctx = context.WithValue(ctx, keyActorID, actorID)
	return context.WithValue(ctx, keyActorType, actorType)
}

// Actor retrieves the actor ID and type from the context.
func Actor(ctx context.Context) (actorID, actorType string, ok bool) {
	id, idOK := ctx.Value(keyActorID).(string)
	t, tOK := ctx.Value(keyActorType).(string)
	return id, t, idOK && tOK && id != ""
}

// WithBearerToken carries the verified caller's raw token for the life of the
// request, so a call this service makes on the caller's behalf can present the
// same identity. Every inter-service route sits behind the same JWT middleware,
// and verified claims cannot be replayed as a credential — only the token can.
//
// Request-scoped only: never log it, never persist it, never put it on an event.
func WithBearerToken(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, keyBearerToken, token)
}

// BearerToken retrieves the caller's token. ok is false outside a request.
func BearerToken(ctx context.Context) (string, bool) {
	v, ok := ctx.Value(keyBearerToken).(string)
	return v, ok && v != ""
}
