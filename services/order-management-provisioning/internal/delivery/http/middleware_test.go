package http

import "testing"

func TestResolveTenantAndBrand(t *testing.T) {
	t.Run("regular caller always gets their own tenant, header ignored", func(t *testing.T) {
		claims := &JWTClaims{TenantID: "tn_own", BrandID: "bx-own", Roles: []string{"order:read"}}
		tenantID, brandID := resolveTenantAndBrand(claims, "tn_other", "bx-other")
		if tenantID != "tn_own" || brandID != "bx-own" {
			t.Fatalf("expected own tenant/brand to win, got tenant=%s brand=%s", tenantID, brandID)
		}
	})

	t.Run("regular caller with no header gets their own tenant", func(t *testing.T) {
		claims := &JWTClaims{TenantID: "tn_own", BrandID: "bx-own", Roles: []string{"order:read"}}
		tenantID, brandID := resolveTenantAndBrand(claims, "", "")
		if tenantID != "tn_own" || brandID != "bx-own" {
			t.Fatalf("expected own tenant/brand, got tenant=%s brand=%s", tenantID, brandID)
		}
	})

	t.Run("platform admin can override to a different tenant via header", func(t *testing.T) {
		claims := &JWTClaims{TenantID: "tn_platform", BrandID: "bx-platform", Roles: []string{"role_platform_admin"}}
		tenantID, brandID := resolveTenantAndBrand(claims, "tn_other", "bx-other")
		if tenantID != "tn_other" || brandID != "bx-other" {
			t.Fatalf("expected override to tn_other/bx-other, got tenant=%s brand=%s", tenantID, brandID)
		}
	})

	t.Run("platform admin with no header override falls back to their own tenant", func(t *testing.T) {
		claims := &JWTClaims{TenantID: "tn_platform", BrandID: "bx-platform", Roles: []string{"role_platform_admin"}}
		tenantID, brandID := resolveTenantAndBrand(claims, "", "")
		if tenantID != "tn_platform" || brandID != "bx-platform" {
			t.Fatalf("expected own tenant/brand, got tenant=%s brand=%s", tenantID, brandID)
		}
	})

	t.Run("platform admin overriding tenant without a brand header keeps their own brand", func(t *testing.T) {
		claims := &JWTClaims{TenantID: "tn_platform", BrandID: "bx-platform", Roles: []string{"role_platform_admin"}}
		tenantID, brandID := resolveTenantAndBrand(claims, "tn_other", "")
		if tenantID != "tn_other" || brandID != "bx-platform" {
			t.Fatalf("expected tenant override but brand unchanged, got tenant=%s brand=%s", tenantID, brandID)
		}
	})

	t.Run("tenant admin does NOT get cross-tenant override - it is scoped to its own tenant", func(t *testing.T) {
		claims := &JWTClaims{TenantID: "tn_own", BrandID: "bx-own", Roles: []string{"role_tenant_admin"}}
		tenantID, brandID := resolveTenantAndBrand(claims, "tn_other", "bx-other")
		if tenantID != "tn_own" || brandID != "bx-own" {
			t.Fatalf("expected role_tenant_admin to NOT bypass, got tenant=%s brand=%s", tenantID, brandID)
		}
	})

	t.Run("normalizes identity-tenancy display prefixes on both paths", func(t *testing.T) {
		claims := &JWTClaims{TenantID: "ten_abc", BrandID: "brnd_def", Roles: []string{"role_platform_admin"}}
		tenantID, brandID := resolveTenantAndBrand(claims, "ten_xyz", "brnd_uvw")
		if tenantID != "xyz" || brandID != "uvw" {
			t.Fatalf("expected normalized override ids, got tenant=%s brand=%s", tenantID, brandID)
		}

		tenantID2, brandID2 := resolveTenantAndBrand(claims, "", "")
		if tenantID2 != "abc" || brandID2 != "def" {
			t.Fatalf("expected normalized own ids, got tenant=%s brand=%s", tenantID2, brandID2)
		}
	})
}

func TestIsPlatformLevelRole(t *testing.T) {
	tests := []struct {
		name  string
		roles []string
		want  bool
	}{
		{"no roles", nil, false},
		{"role_platform_admin", []string{"role_platform_admin"}, true},
		{"Platform Owner", []string{"Platform Owner"}, true},
		{"role_tenant_admin is not platform-level", []string{"role_tenant_admin"}, false},
		{"Tenant Admin is not platform-level", []string{"Tenant Admin"}, false},
		{"unrelated scope", []string{"order:read"}, false},
		{"platform admin among other roles", []string{"order:read", "role_platform_admin"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isPlatformLevelRole(tt.roles); got != tt.want {
				t.Errorf("isPlatformLevelRole(%v) = %v, want %v", tt.roles, got, tt.want)
			}
		})
	}
}
