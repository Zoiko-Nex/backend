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
		name     string
		roles    []string
		platform bool // identity-tenancy's platform_tenant claim
		reason   string
		ok       bool
		status   int
	}{
		{"no reason, ordinary user", []string{"integration:connector:approve"}, false, "", true, 0},
		{"reason, ordinary user", []string{"integration:connector:approve"}, false, "solo run on the dev server", false, http.StatusForbidden},
		{"reason, tenant admin", []string{"role_tenant_admin"}, false, "solo run on the dev server", false, http.StatusForbidden},
		{"reason, platform admin", []string{"role_platform_admin"}, true, "solo run on the dev server", true, 0},
		{"reason, super_admin", []string{"super_admin"}, true, "solo run on the dev server", true, 0},
		{"short reason, platform admin", []string{"role_platform_admin"}, true, "short", false, http.StatusUnprocessableEntity},
		// A platform role name without the platform_tenant claim is one a
		// tenant could hold, so it overrides nothing.
		{"reason, super_admin outside the platform tenant", []string{"super_admin"}, false, "solo run on the dev server", false, http.StatusForbidden},
		{"reason, platform admin role outside the platform tenant", []string{"role_platform_admin"}, false, "solo run on the dev server", false, http.StatusForbidden},
	}
	for _, tc := range cases {
		r := httptest.NewRequest(http.MethodPost, "/v1/activations/x/activate", nil)
		r = r.WithContext(context.WithValue(r.Context(), claimsCtxKey, &JWTClaims{Sub: "u", Roles: tc.roles, PlatformTenant: tc.platform}))
		w := httptest.NewRecorder()
		_, ok := h.soloOverride(w, r, tc.reason)
		if ok != tc.ok || (!ok && w.Code != tc.status) {
			t.Errorf("%s: ok=%v status=%d", tc.name, ok, w.Code)
		}
	}
}
