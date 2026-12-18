package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestUnitPortOutValidationAdmitsOnlyThePlatformService(t *testing.T) {
	const target = "22222222-2222-2222-2222-222222222222"
	var seenTenant string
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenTenant = GetTenantID(r.Context())
		w.WriteHeader(http.StatusNoContent)
	})
	h := RequirePlatformService(ScopePortOutValidate)(next)

	service := JWTClaims{PlatformTenant: true, IdentityType: "Machine", Roles: []string{ScopePortOutValidate}}
	cases := []struct {
		name   string
		claims *JWTClaims
		tenant string
		want   int
	}{
		{"platform service with scope", &service, target, http.StatusNoContent},
		{"tenant prefix accepted", &service, "ten_" + target, http.StatusNoContent},
		{"no tenant named", &service, "", http.StatusBadRequest},
		{"no claims", nil, target, http.StatusForbidden},
		{"platform admin person", &JWTClaims{PlatformTenant: true, IdentityType: "Human", Roles: []string{"role_platform_admin", ScopePortOutValidate}}, target, http.StatusForbidden},
		{"tenant admin machine", &JWTClaims{IdentityType: "Machine", Roles: []string{"role_tenant_admin", ScopePortOutValidate}}, target, http.StatusForbidden},
		{"platform machine without scope", &JWTClaims{PlatformTenant: true, IdentityType: "Machine", Roles: []string{"role_platform_admin"}}, target, http.StatusForbidden},
		{"scope only as substring", &JWTClaims{PlatformTenant: true, IdentityType: "Machine", Roles: []string{ScopePortOutValidate + ":x"}}, target, http.StatusForbidden},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			seenTenant = ""
			r := httptest.NewRequest(http.MethodPost, "/v1/port-out-validations", nil)
			if c.claims != nil {
				r = r.WithContext(context.WithValue(r.Context(), claimsKey, c.claims))
			}
			if c.tenant != "" {
				r.Header.Set("X-Tenant-ID", c.tenant)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != c.want {
				t.Fatalf("status %d, want %d", w.Code, c.want)
			}
			if c.want == http.StatusNoContent && seenTenant != target {
				t.Fatalf("tenant %q", seenTenant)
			}
		})
	}
}
