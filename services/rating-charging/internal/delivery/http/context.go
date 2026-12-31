package http

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/zoiko/zoikonex/packages/platform/authz"
)

type contextKey string

const (
	tenantIDKey      contextKey = "tenant_id"
	correlationIDKey contextKey = "correlation_id"
)

func getTenantID(ctx context.Context) string {
	if v, ok := ctx.Value(tenantIDKey).(string); ok {
		return v
	}
	// Fallback to legacy string key if needed during migration
	if v, ok := ctx.Value("tenant_id").(string); ok {
		return v
	}
	return ""
}

func getCorrelationID(ctx context.Context) string {
	if v, ok := ctx.Value(correlationIDKey).(string); ok {
		return v
	}
	if v, ok := ctx.Value("correlation_id").(string); ok {
		return v
	}
	return ""
}

// rolesKey carries the verified token's roles claim.
type rolesKey struct{}

func requestRoles(r *http.Request) []string {
	roles, _ := r.Context().Value(rolesKey{}).([]string)
	return roles
}

func denyAction(w http.ResponseWriter, r *http.Request, action string) {
	writeErrorCtx(w, r, http.StatusForbidden, "FORBIDDEN", "access denied – missing permission: "+action)
}

// requireAction guards a route with a rating action (rating:read / rating:write).
func requireAction(action string, h http.HandlerFunc) http.Handler {
	return authz.RequireAction(action, requestRoles, denyAction)(h)
}

// recordReader carries who asks, for customerRecords.
type recordReader struct{}

// customerRecords guards a route that shows customers' usage or balances: only
// for staff who work on them without the customer, and services.
func customerRecords(logger *slog.Logger) func(http.Handler) http.Handler {
	return authz.RequireRecords(logger, func(r *http.Request) authz.Reader {
		by, _ := r.Context().Value(recordReader{}).(authz.Reader)
		return by
	}, func(w http.ResponseWriter, r *http.Request) {
		writeErrorCtx(w, r, http.StatusForbidden, authz.RecordRefused, authz.RecordRefusedMessage)
	})
}
