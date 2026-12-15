package http

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Only a super-admin may send an override reason; anyone else is refused
// outright, never silently treated as if no reason had been sent.
func TestSoloOverrideIsSuperAdminOnly(t *testing.T) {
	h := &HTTPHandler{logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	cases := []struct {
		name   string
		roles  []string
		reason string
		ok     bool
		status int
	}{
		{"no reason, ordinary user", []string{"integration:connector:approve"}, "", true, 0},
		{"reason, ordinary user", []string{"integration:connector:approve"}, "solo run on the dev server", false, http.StatusForbidden},
		{"reason, tenant admin", []string{"role_tenant_admin"}, "solo run on the dev server", false, http.StatusForbidden},
		{"reason, platform admin", []string{"role_platform_admin"}, "solo run on the dev server", true, 0},
		{"reason, super_admin", []string{"super_admin"}, "solo run on the dev server", true, 0},
		{"short reason, platform admin", []string{"role_platform_admin"}, "short", false, http.StatusUnprocessableEntity},
	}
	for _, tc := range cases {
		r := httptest.NewRequest(http.MethodPost, "/v1/activations/x/activate", nil)
		r = r.WithContext(context.WithValue(r.Context(), claimsCtxKey, &JWTClaims{Sub: "u", Roles: tc.roles}))
		w := httptest.NewRecorder()
		_, ok := h.soloOverride(w, r, tc.reason)
		if ok != tc.ok || (!ok && w.Code != tc.status) {
			t.Errorf("%s: ok=%v status=%d", tc.name, ok, w.Code)
		}
	}
}
