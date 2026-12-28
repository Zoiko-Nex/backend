package http

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// Only a platform machine identity given exactly the scope may name a tenant.
func TestRequirePlatformService(t *testing.T) {
	t.Setenv("ALLOW_DEV_JWT", "true")
	verifier, err := NewJWTVerifier("")
	if err != nil {
		t.Fatal(err)
	}
	const own, other = "10000000-0000-0000-0000-000000000001", "20000000-0000-0000-0000-000000000002"
	var saw string
	h := AuthMiddleware(verifier)(RequirePlatformService(ScopeTaxDecide)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		saw = getTenantIDFromCtx(r.Context())
	})))
	for name, c := range map[string]struct {
		role, identity string
		platform       bool
		tenant         string
		want           int
	}{
		"the bill run":       {ScopeTaxDecide, "Machine", true, other, 200},
		"no tenant named":    {ScopeTaxDecide, "Machine", true, "", 400},
		"a tenant's machine": {ScopeTaxDecide, "Machine", false, other, 403},
		"a person":           {ScopeTaxDecide, "Human", true, other, 403},
		"another scope":      {"platform:*", "Machine", true, other, 403},
		"a super admin":      {"role_platform_admin", "Human", true, other, 403},
	} {
		saw = ""
		tok, err := verifier.SignToken(JWTClaims{Sub: "s", TenantID: own, IdentityType: c.identity, PlatformTenant: c.platform,
			Roles: []string{c.role}, Iat: time.Now().Unix(), Exp: time.Now().Add(time.Minute).Unix()})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, "/v1/service-tax-decisions", nil)
		r.Header.Set("Authorization", "Bearer "+tok)
		r.Header.Set("X-Tenant-ID", c.tenant)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != c.want || (c.want == 200) != (saw == other) {
			t.Errorf("%s: status %d tenant %q, want %d", name, rec.Code, saw, c.want)
		}
	}
}
