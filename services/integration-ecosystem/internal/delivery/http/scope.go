package http

import (
	"context"
	"net/http"
	"strings"
)

// claimsCtxKey carries the verified JWT claims so scope checks and audit fields
// can read them. AuthMiddleware populates it.
const claimsCtxKey contextKey = "jwt_claims"

// GetClaims returns the verified claims, or nil for an unauthenticated request.
func GetClaims(ctx context.Context) *JWTClaims {
	c, _ := ctx.Value(claimsCtxKey).(*JWTClaims)
	return c
}

// ActorFromContext identifies who performed an action, for certification records
// and audit trails. Falls back to the subject when no email claim is present
// (machine identities carry no email).
func ActorFromContext(ctx context.Context) string {
	c := GetClaims(ctx)
	if c == nil {
		return "unknown"
	}
	if c.Email != "" {
		return c.Email
	}
	if c.Sub != "" {
		return c.Sub
	}
	return "unknown"
}

// scopeMatches mirrors identity-tenancy's implementation exactly (see its
// middleware.go). Keeping the semantics identical across services matters more
// than sharing the code: a scope that grants access in one service and not
// another is the kind of inconsistency that becomes a security incident.
func scopeMatches(granted, requiredScope string) bool {
	granted = strings.ToLower(granted)
	requiredScope = strings.ToLower(requiredScope)
	if granted == "*" || granted == requiredScope {
		return true
	}
	if prefix, ok := strings.CutSuffix(granted, ":*"); ok {
		return requiredScope == prefix || strings.HasPrefix(requiredScope, prefix+":")
	}
	return false
}

// isTrustedPlatformAdmin reports whether a verified token carries platform-admin
// authority: a platform-admin role name AND identity-tenancy's platform_tenant
// assertion. A role name alone is not trusted. Role names come from roles a
// tenant administrator can create, so before identity-tenancy reserved these
// names any tenant could hold "Platform Owner". platform_tenant is set only by
// identity-tenancy, from its own lookup of the subject's tenant, and is part of
// the signed token. Tokens issued before identity-tenancy set it lose platform
// authority until they are refreshed (access tokens live 15 minutes).
func isTrustedPlatformAdmin(claims *JWTClaims) bool {
	if claims == nil || !claims.PlatformTenant {
		return false
	}
	for _, role := range claims.Roles {
		if role == "role_platform_admin" || role == "Platform Owner" {
			return true
		}
	}
	return false
}

// RequireScope asserts the caller holds the required scope or an admin role.
//
// A trusted platform admin (see isTrustedPlatformAdmin) satisfies anything;
// role_tenant_admin / "Tenant Admin" satisfy any non-"platform:" scope within
// their own tenant; otherwise a granted role must match the scope string.
//
// This is what separates the two kinds of route in this service. Reading your own
// connectors is ordinary tenant-admin work. Registering an operation, or invoking
// a provider with platform credentials, is not — those carry explicit scopes so
// they can be granted to a service account without handing over tenant admin.
func RequireScope(requiredScope string) func(http.Handler) http.Handler {
	isPlatformScope := strings.HasPrefix(requiredScope, "platform:")
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			claims := GetClaims(r.Context())
			if claims == nil {
				respondError(w, r, http.StatusForbidden, "FORBIDDEN", "Access denied — missing subject credentials.")
				return
			}

			if isTrustedPlatformAdmin(claims) {
				next.ServeHTTP(w, r)
				return
			}
			for _, role := range claims.Roles {
				if !isPlatformScope && (role == "role_tenant_admin" || role == "Tenant Admin") {
					next.ServeHTTP(w, r)
					return
				}
			}
			for _, role := range claims.Roles {
				if scopeMatches(role, requiredScope) {
					next.ServeHTTP(w, r)
					return
				}
			}

			respondError(w, r, http.StatusForbidden, "INSUFFICIENT_SCOPE",
				"Access denied — this operation requires the "+requiredScope+" scope.")
		})
	}
}
