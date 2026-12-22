package http

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// GET needs billing:read and every other method billing:write; a role whose
// name only mentions the domain passes nothing (backend #117).
func TestRequireDomain(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	h := RequireDomain("billing")(ok)
	for _, c := range []struct {
		method string
		roles  []string
		want   int
	}{
		{http.MethodGet, []string{"billing:read"}, http.StatusNoContent},
		{http.MethodPost, []string{"billing:read"}, http.StatusForbidden},
		{http.MethodPost, []string{"billing:write"}, http.StatusNoContent},
		{http.MethodDelete, []string{"billing:*"}, http.StatusNoContent},
		{http.MethodGet, []string{"billing_viewer"}, http.StatusForbidden},
		{http.MethodGet, []string{"rebilling:read"}, http.StatusForbidden},
		{http.MethodPost, []string{"role_tenant_admin"}, http.StatusNoContent},
	} {
		r := httptest.NewRequest(c.method, "/v1/invoices", nil)
		r = r.WithContext(withClaims(r.Context(), &JWTClaims{Roles: c.roles}))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != c.want {
			t.Errorf("%s with %v: status %d, want %d", c.method, c.roles, rec.Code, c.want)
		}
	}
}
