package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Platform-admin authority (X-Tenant-ID / X-Brand-ID override, the RequireScope
// bypass, platform gateway calls) needs a platform-admin role name AND
// identity-tenancy's platform_tenant assertion. A role name alone came from a
// role a tenant administrator could create, so it is not trusted.

var forgedPlatformRoles = [][]string{
	{"role_platform_admin"},
	{"Platform Owner"},
	{"role_platform_admin", "Platform Owner", "integration:connector:write"},
}

func TestATenantIssuedPlatformRoleCannotOverrideTheTenant(t *testing.T) {
	v := isoVerifier(t)
	for _, roles := range forgedPlatformRoles {
		for _, h := range []struct{ tenant, brand string }{
			{isoOtherTenant, isoOtherBrand}, // both
			{isoOtherTenant, ""},            // X-Tenant-ID alone
			{"", isoOtherBrand},             // X-Brand-ID alone
		} {
			tenant, brand, rec, audit := overrideCallAs(t, v, false, roles, h.tenant, h.brand)
			if rec.Code != http.StatusNoContent || tenant != isoTokenTenant || brand != isoTokenBrand {
				t.Fatalf("roles %v without platform_tenant, headers %q/%q: %d, acted as %s/%s; want the token's %s/%s",
					roles, h.tenant, h.brand, rec.Code, tenant, brand, isoTokenTenant, isoTokenBrand)
			}
			if audit != "" {
				t.Fatalf("roles %v: an ignored header was audited as an override: %s", roles, audit)
			}
		}
		// Treated as an ordinary caller: a malformed header is ignored, not validated.
		if tenant, _, rec, _ := overrideCallAs(t, v, false, roles, "not-a-uuid", "brand-x"); rec.Code != http.StatusNoContent || tenant != isoTokenTenant {
			t.Fatalf("roles %v with malformed headers: %d, acted as %s", roles, rec.Code, tenant)
		}
	}
}

func TestThePlatformClaimWithoutAPlatformRoleCannotOverrideTheTenant(t *testing.T) {
	v := isoVerifier(t)
	for _, roles := range [][]string{nil, {"role_tenant_admin"}, {"integration:connector:write"}, {"super_admin"}} {
		tenant, brand, rec, audit := overrideCallAs(t, v, true, roles, isoOtherTenant, isoOtherBrand)
		if rec.Code != http.StatusNoContent || tenant != isoTokenTenant || brand != isoTokenBrand || audit != "" {
			t.Fatalf("platform_tenant with roles %v: %d, acted as %s/%s, audit %q; want the token's tenant and no override",
				roles, rec.Code, tenant, brand, audit)
		}
	}
}

func scopeCheck(t *testing.T, scope string, claims *JWTClaims) int {
	t.Helper()
	h := RequireScope(scope)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	req = req.WithContext(context.WithValue(req.Context(), claimsCtxKey, claims))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

func TestATenantIssuedPlatformRoleGetsNoScopeBypass(t *testing.T) {
	for _, scope := range []string{"platform:integration:invoke", "integration:dlq:write", "integration:connector:write"} {
		for _, roles := range forgedPlatformRoles {
			if code := scopeCheck(t, scope, &JWTClaims{Roles: roles}); code == http.StatusNoContent && !grantsScope(roles, scope) {
				t.Errorf("scope %s: roles %v without platform_tenant were let through", scope, roles)
			}
		}
		// Legitimate platform admins keep the bypass.
		for _, role := range []string{"role_platform_admin", "Platform Owner"} {
			if code := scopeCheck(t, scope, &JWTClaims{Roles: []string{role}, PlatformTenant: true}); code != http.StatusNoContent {
				t.Errorf("scope %s: platform admin %q was refused (%d)", scope, role, code)
			}
		}
	}
}

// grantsScope reports whether one of roles is itself a matching scope, which
// legitimately passes RequireScope regardless of any admin role.
func grantsScope(roles []string, scope string) bool {
	for _, r := range roles {
		if scopeMatches(r, scope) {
			return true
		}
	}
	return false
}

func TestPlatformCallerNeedsThePlatformIdentity(t *testing.T) {
	call := func(claims *JWTClaims) bool {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		return isPlatformCaller(req.WithContext(context.WithValue(req.Context(), claimsCtxKey, claims)))
	}
	for _, roles := range forgedPlatformRoles {
		if call(&JWTClaims{Roles: roles}) {
			t.Errorf("roles %v without platform_tenant were treated as a platform caller", roles)
		}
	}
	if call(&JWTClaims{Roles: []string{"integration:connector:write"}, PlatformTenant: true}) {
		t.Error("platform_tenant without a platform role was treated as a platform caller")
	}
	if !call(&JWTClaims{Roles: []string{"Platform Owner"}, PlatformTenant: true}) {
		t.Error("a platform admin with platform_tenant was not treated as a platform caller")
	}
}
