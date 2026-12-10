package http

import (
	"context"
	"net/http"
	"strings"
)

// FormsReadScope lets a non-admin operator read submissions. Platform admins
// hold it implicitly.
const FormsReadScope = "platform:forms:read"

type claimsKey struct{}

// GetClaims returns the verified JWT claims attached by RequireFormsReader, or nil.
func GetClaims(ctx context.Context) *JWTClaims {
	v, _ := ctx.Value(claimsKey{}).(*JWTClaims)
	return v
}

// RequireFormsReader guards the read side of the public forms.
//
// Submitting a form is public: a prospect has no account. Reading submissions
// is not. They hold names, work emails, phone numbers, messages and career
// applicants' résumés, and before this every list and résumé route was open to
// anyone who could reach the service. Submissions belong to the platform, not
// to a tenant, so only a platform admin or a holder of platform:forms:read
// may read them. A tenant admin may not.
func RequireFormsReader(verifier *JWTVerifier) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !ok || strings.TrimSpace(token) == "" {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"code": "UNAUTHORIZED", "message": "missing or invalid Bearer token"})
				return
			}
			claims, err := verifier.VerifyToken(token)
			if err != nil {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"code": "UNAUTHORIZED", "message": "token validation failed: " + err.Error()})
				return
			}
			if !canReadForms(claims.Roles) {
				writeJSON(w, http.StatusForbidden, map[string]string{"code": "INSUFFICIENT_SCOPE", "message": "reading form submissions requires the " + FormsReadScope + " scope"})
				return
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), claimsKey{}, claims)))
		})
	}
}

// canReadForms applies the platform's role rules (see integration-ecosystem
// RequireScope): platform admin roles satisfy any scope; otherwise a granted
// role must equal the scope or be a wildcard covering it. Tenant admin is
// deliberately not enough, because this is a platform scope.
func canReadForms(roles []string) bool {
	for _, role := range roles {
		switch role {
		case "role_platform_admin", "Platform Owner", "super_admin":
			return true
		}
		g := strings.ToLower(role)
		if g == "*" || g == FormsReadScope {
			return true
		}
		if prefix, ok := strings.CutSuffix(g, ":*"); ok && (FormsReadScope == prefix || strings.HasPrefix(FormsReadScope, prefix+":")) {
			return true
		}
	}
	return false
}
