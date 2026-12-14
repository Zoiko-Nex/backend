package http

import (
	"context"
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
