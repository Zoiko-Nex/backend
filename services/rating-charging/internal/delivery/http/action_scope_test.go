package http

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/authz"
)

// The roles claim of a verified token must reach the action check: no
// permission → 403, the domain action or an admin role → through.
func TestRouteActionCheckUsesVerifiedRoles(t *testing.T) {
	t.Setenv("ALLOW_DEV_JWT", "true")
	verifier, err := NewJWTVerifier("")
	if err != nil {
		t.Fatalf("verifier: %v", err)
	}
	const action = "rating:write"
	var ok http.HandlerFunc = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }
	h := AuthMiddleware(verifier)(requireAction(action, ok))

	for _, c := range []struct {
		roles []string
		want  int
	}{
		{nil, http.StatusForbidden},
		{[]string{"rating:read"}, http.StatusForbidden},
		{[]string{"rating-analyst"}, http.StatusForbidden},
		{[]string{"rating:write"}, http.StatusNoContent},
		{[]string{"rating:*"}, http.StatusNoContent},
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

// Customers' records need the back-office permission, or a service's token.
func TestRecordsNeedTheBackOfficePermission(t *testing.T) {
	t.Setenv("ALLOW_DEV_JWT", "true")
	verifier, err := NewJWTVerifier("")
	if err != nil {
		t.Fatal(err)
	}
	h := AuthMiddleware(verifier)(customerRecords(slog.New(slog.NewTextHandler(io.Discard, nil)))(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})))
	for _, c := range []struct {
		kind  string
		roles []string
		want  int
	}{
		{"Human", []string{"rating:*"}, http.StatusForbidden},
		{"Human", []string{"rating:read", authz.RecordWork}, http.StatusOK},
		{"Human", []string{"role_tenant_admin"}, http.StatusOK},
		{"Machine", []string{"rating:read"}, http.StatusOK},
	} {
		tok, err := verifier.SignToken(JWTClaims{Sub: "user-1", TenantID: "10000000-0000-0000-0000-000000000001", IdentityType: c.kind, Roles: c.roles,
			Iat: time.Now().Unix(), Exp: time.Now().Add(time.Minute).Unix()})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodGet, "/v1/x", nil)
		r.Header.Set("Authorization", "Bearer "+tok)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("%s %v: %d, want %d", c.kind, c.roles, w.Code, c.want)
		}
	}
}
