package http

import (
	"github.com/zoiko/zoikonex/packages/platform/authz"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// The roles claim of a verified token must reach the action check: no
// permission → 403, the domain action or an admin role → through.
func TestRouteActionCheckUsesVerifiedRoles(t *testing.T) {
	t.Setenv("ALLOW_DEV_JWT", "true")
	verifier, err := NewJWTVerifier("")
	if err != nil {
		t.Fatalf("verifier: %v", err)
	}
	const action = "evidence:write"
	var ok http.HandlerFunc = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }
	h := authMiddleware(verifier)(authz.RequireAction(action, requestRoles, denyAction)(ok))

	for _, c := range []struct {
		roles []string
		want  int
	}{
		{nil, http.StatusForbidden},
		{[]string{"evidence:read"}, http.StatusForbidden},
		{[]string{"evidence-analyst"}, http.StatusForbidden},
		{[]string{"evidence:write"}, http.StatusNoContent},
		{[]string{"evidence:*"}, http.StatusNoContent},
		{[]string{"role_tenant_admin"}, http.StatusNoContent},
	} {
		tok, err := verifier.SignToken(JWTClaims{
			Sub: "user-1", TenantID: "10000000-0000-0000-0000-000000000001",
			BrandID: "20000000-0000-0000-0000-000000000001", Roles: c.roles,
			Iat: time.Now().Unix(), Exp: time.Now().Add(time.Minute).Unix(),
		})
		if err != nil {
			t.Fatalf("sign: %v", err)
		}
		req := httptest.NewRequest(http.MethodPost, "/v1/x", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != c.want {
			t.Errorf("roles %v: status %d, want %d (%s)", c.roles, rec.Code, c.want, rec.Body.String())
		}
	}
}
