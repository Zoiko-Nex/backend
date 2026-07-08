package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"zoikonex/identity-tenancy/internal/repository/postgres"
)

func withClaimsAndTenant(claims *JWTClaims, headerTenant string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/v1/users", nil)
	ctx := req.Context()
	if claims != nil {
		ctx = context.WithValue(ctx, ClaimsKey, claims)
	}
	ctx = context.WithValue(ctx, postgres.TenantIDKey, headerTenant)
	return req.WithContext(ctx)
}

func TestRequireTenantMatchOrPlatformAdmin(t *testing.T) {
	terminal := func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }
	handler := RequireTenantMatchOrPlatformAdmin(http.HandlerFunc(terminal))

	t.Run("rejects a regular user whose header tenant differs from their own", func(t *testing.T) {
		req := withClaimsAndTenant(&JWTClaims{TenantID: "tn_own", Roles: []string{"tenant:user:read"}}, "tn_other")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403, got %d", rec.Code)
		}
	})

	t.Run("allows a regular user whose header tenant matches their own", func(t *testing.T) {
		req := withClaimsAndTenant(&JWTClaims{TenantID: "tn_own", Roles: []string{"tenant:user:read"}}, "tn_own")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
	})

	t.Run("allows a platform admin to act on a different tenant", func(t *testing.T) {
		req := withClaimsAndTenant(&JWTClaims{TenantID: "tn_platform", Roles: []string{"role_platform_admin"}}, "tn_other")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
	})

	t.Run("rejects a tenant admin acting on a different tenant - tenant admin is not platform-wide", func(t *testing.T) {
		req := withClaimsAndTenant(&JWTClaims{TenantID: "tn_own", Roles: []string{"role_tenant_admin"}}, "tn_other")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 (role_tenant_admin must not bypass cross-tenant check), got %d", rec.Code)
		}
	})

	t.Run("rejects when there are no claims at all", func(t *testing.T) {
		req := withClaimsAndTenant(nil, "tn_other")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", rec.Code)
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
		{"unrelated scope", []string{"tenant:user:read"}, false},
		{"platform admin among other roles", []string{"tenant:user:read", "role_platform_admin"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isPlatformLevelRole(tt.roles); got != tt.want {
				t.Errorf("isPlatformLevelRole(%v) = %v, want %v", tt.roles, got, tt.want)
			}
		})
	}
}
