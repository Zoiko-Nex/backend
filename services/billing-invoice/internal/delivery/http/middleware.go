package http

import (
	"context"
	"net/http"
	"strings"

	"github.com/zoiko/zoikonex/packages/platform/contextkeys"
)

type claimsKey struct{}

func withClaims(ctx context.Context, claims *JWTClaims) context.Context {
	return context.WithValue(ctx, claimsKey{}, claims)
}

// GetClaims returns the verified JWT claims attached by AuthMiddleware, or nil.
func GetClaims(r *http.Request) *JWTClaims {
	v, _ := r.Context().Value(claimsKey{}).(*JWTClaims)
	return v
}

// normalizeID strips the identity-tenancy display prefixes (ten_, brnd_, usr_,
// brand_) from an identifier so it can be cast to ::uuid by the repositories.
// A bare UUID (or any value without a known prefix) is returned unchanged.
func normalizeID(id string) string {
	for _, prefix := range []string{"ten_", "brnd_", "brand_", "usr_", "user_"} {
		if strings.HasPrefix(id, prefix) {
			return strings.TrimPrefix(id, prefix)
		}
	}
	return id
}

// AuthMiddleware validates the Bearer JWT issued by identity-tenancy and derives
// tenant/brand context from its claims — architecture rule: tenant context comes
// from the JWT, never from a request header or body. identity-tenancy mints
// prefixed identifiers (ten_<uuid>, brnd_<uuid>); we normalize them to the bare
// UUIDs the billing.* tables store and cast.
func AuthMiddleware(verifier *JWTVerifier) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authHeader := r.Header.Get("Authorization")
			if authHeader == "" || !strings.HasPrefix(authHeader, "Bearer ") {
				writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "missing or invalid Bearer token")
				return
			}
			claims, err := verifier.VerifyToken(strings.TrimPrefix(authHeader, "Bearer "))
			if err != nil {
				writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "token validation failed: "+err.Error())
				return
			}
			ctx := contextkeys.WithTenantID(r.Context(), normalizeID(claims.TenantID))
			if claims.BrandID != "" {
				ctx = contextkeys.WithBrandID(ctx, normalizeID(claims.BrandID))
			}
			if claims.Sub != "" {
				ctx = contextkeys.WithActor(ctx, claims.Sub, claims.IdentityType)
			}
			ctx = withClaims(ctx, claims)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// RequireScope asserts the authenticated subject holds the required scope/role.
// Tenant and platform admins pass every check; otherwise a role substring match
// against the required scope is required. Mirrors identity-tenancy's gate.
func RequireScope(requiredScope string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			claims := GetClaims(r)
			if claims == nil {
				writeError(w, http.StatusForbidden, "UNAUTHORIZED", "access denied – missing subject credentials")
				return
			}

			hasAccess := false
			for _, role := range claims.Roles {
				if role == "role_tenant_admin" || role == "role_platform_admin" || role == "Platform Owner" || role == "Tenant Admin" {
					hasAccess = true
					break
				}
			}
			if !hasAccess {
				for _, role := range claims.Roles {
					if strings.Contains(strings.ToLower(role), strings.ToLower(requiredScope)) {
						hasAccess = true
						break
					}
				}
			}

			if !hasAccess {
				writeError(w, http.StatusForbidden, "UNAUTHORIZED", "access denied – missing required scope: "+requiredScope)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
