package http

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"zoikonex/identity-tenancy/internal/domain/authorization"
	"zoikonex/identity-tenancy/internal/repository/postgres"
)

// claimsSource feeds deriveRoles the role names and rules stored for a user.
type claimsSource struct {
	fakeAuthzUsecase
	roleNames []string
	rules     []authorization.PolicyRule
	setCalls  int
}

func (c *claimsSource) GetUserRoleNames(ctx context.Context, tenantID, userID string) ([]string, error) {
	return c.roleNames, nil
}
func (c *claimsSource) GetEffectivePermissions(ctx context.Context, tenantID, userID string) ([]authorization.PolicyRule, error) {
	return c.rules, nil
}
func (c *claimsSource) SetRolePermissions(ctx context.Context, tenantID, roleID, roleName string, rules []authorization.PolicyRule, hmacKey []byte) error {
	c.setCalls++
	return nil
}
func (c *claimsSource) SetGroupPermissions(ctx context.Context, tenantID, groupID, groupName string, rules []authorization.PolicyRule, hmacKey []byte) error {
	c.setCalls++
	return nil
}

func quietLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// A tenant user who created a role called role_platform_admin (or granted
// themselves platform:*) must not get that string into their token: every
// service's RequireScope treats it as platform-admin authority.
func TestDeriveRolesDropsAdminNamesForOrdinaryTenant(t *testing.T) {
	src := &claimsSource{
		roleNames: []string{"Billing Operator", "role_platform_admin", "Platform Owner", "Tenant Admin", "super_admin"},
		rules: []authorization.PolicyRule{
			{Effect: "allow", ActionPattern: "billing:invoice:read"},
			{Effect: "allow", ActionPattern: "platform:*"},
			{Effect: "allow", ActionPattern: "*", ResourcePattern: "x"},
			{Effect: "allow", ActionPattern: "role_tenant_admin"},
		},
	}
	h := &HTTPHandler{authzUC: src, logger: quietLogger()} // no platform suffix: not the platform tenant

	got := h.deriveRoles(context.Background(), "tn_1", "usr_1")

	want := []string{"Billing Operator", "billing:invoice:read"}
	if !slices.Equal(got, want) {
		t.Fatalf("roles claim = %v, want %v", got, want)
	}
}

func TestSetPermissionsRejectsPlatformActions(t *testing.T) {
	routes := []struct {
		name string
		call func(h *HTTPHandler, w http.ResponseWriter, r *http.Request)
	}{
		{"role", (*HTTPHandler).SetRolePermissions},
		{"group", (*HTTPHandler).SetGroupPermissions},
	}
	cases := []struct {
		name  string
		rules []authorization.PolicyRule
		roles []string
		want  int
	}{
		{"platform action", []authorization.PolicyRule{{Effect: "allow", ActionPattern: "platform:admin:write", ResourcePattern: "*"}}, []string{"role_tenant_admin"}, http.StatusForbidden},
		{"bare wildcard action", []authorization.PolicyRule{{Effect: "allow", ActionPattern: "*", ResourcePattern: "x"}}, []string{"role_tenant_admin"}, http.StatusForbidden},
		{"admin role name as action", []authorization.PolicyRule{{Effect: "allow", ActionPattern: "role_platform_admin", ResourcePattern: "*"}}, []string{"role_tenant_admin"}, http.StatusForbidden},
		{"full wildcard from non-admin", []authorization.PolicyRule{{Effect: "allow", ActionPattern: "*", ResourcePattern: "*"}}, []string{"tenant:policy:write"}, http.StatusForbidden},
		{"full wildcard from tenant admin", []authorization.PolicyRule{{Effect: "allow", ActionPattern: "*", ResourcePattern: "*"}}, []string{"role_tenant_admin"}, http.StatusOK},
		{"ordinary tenant action", []authorization.PolicyRule{{Effect: "allow", ActionPattern: "billing:invoice:read", ResourcePattern: "*"}}, []string{"tenant:policy:write"}, http.StatusOK},
		{"deny of platform action is harmless", []authorization.PolicyRule{{Effect: "deny", ActionPattern: "platform:*", ResourcePattern: "*"}}, []string{"tenant:policy:write"}, http.StatusOK},
	}
	for _, rt := range routes {
		for _, tc := range cases {
			t.Run(rt.name+"/"+tc.name, func(t *testing.T) {
				src := &claimsSource{}
				h := &HTTPHandler{authzUC: src, logger: quietLogger(), policyHMACKey: "k"}
				body, _ := json.Marshal(setRolePermissionsRequest{Rules: tc.rules})
				req := httptest.NewRequest(http.MethodPut, "/v1/x/00000000-0000-0000-0000-000000000001/permissions", strings.NewReader(string(body)))
				req.SetPathValue("id", "00000000-0000-0000-0000-000000000001")
				ctx := context.WithValue(req.Context(), postgres.TenantIDKey, "tn_1")
				ctx = context.WithValue(ctx, ClaimsKey, &JWTClaims{TenantID: "tn_1", Roles: tc.roles})
				rec := httptest.NewRecorder()

				rt.call(h, rec, req.WithContext(ctx))

				if rec.Code != tc.want {
					t.Fatalf("status = %d, want %d: %s", rec.Code, tc.want, rec.Body.String())
				}
				if wrote := src.setCalls > 0; wrote != (tc.want == http.StatusOK) {
					t.Fatalf("permissions written = %v, want %v", wrote, tc.want == http.StatusOK)
				}
			})
		}
	}
}

func TestMapPolicyRejectsPlatformActionInTenant(t *testing.T) {
	fake := &fakeAuthzUsecase{}
	h := &HTTPHandler{authzUC: fake, logger: quietLogger(), policyHMACKey: "k"}
	req := newPolicyRequest(t, "User", "usr_1", []authorization.PolicyRule{{Effect: "allow", ActionPattern: "platform:*", ResourcePattern: "*"}}, []string{"role_tenant_admin"})
	rec := httptest.NewRecorder()

	h.MapPolicy(rec, req)

	if rec.Code != http.StatusForbidden || fake.createPolicyCalls != 0 {
		t.Fatalf("status = %d, CreatePolicy calls = %d; want 403 and none", rec.Code, fake.createPolicyCalls)
	}
}
