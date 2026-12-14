package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"zoikonex/identity-tenancy/internal/domain/authorization"
	"zoikonex/identity-tenancy/internal/repository/postgres"
	authzUC "zoikonex/identity-tenancy/internal/usecase/authorization"
)

// fakeAuthzUsecase is a minimal stand-in for authzUC.AuthorizationUsecase.
// Only CreatePolicy records calls; every other method is an unused stub.
type fakeAuthzUsecase struct {
	createPolicyCalls int
	createPolicyErr   error
}

func (f *fakeAuthzUsecase) CreateRole(ctx context.Context, id, tenantID, name, description string) error {
	return nil
}
func (f *fakeAuthzUsecase) CreatePermission(ctx context.Context, id, name, action, pattern string) error {
	return nil
}
func (f *fakeAuthzUsecase) ListPermissions(ctx context.Context) ([]authorization.Permission, error) {
	return nil, nil
}
func (f *fakeAuthzUsecase) CreatePolicy(ctx context.Context, id, tenantID, name, subjectType, subjectID string, rules []authorization.PolicyRule, hmacKey []byte) error {
	f.createPolicyCalls++
	return f.createPolicyErr
}
func (f *fakeAuthzUsecase) UpdatePolicy(ctx context.Context, id string, rules []authorization.PolicyRule, hmacKey []byte) error {
	return nil
}
func (f *fakeAuthzUsecase) CreateGroup(ctx context.Context, id, tenantID, name string) error {
	return nil
}
func (f *fakeAuthzUsecase) ListGroups(ctx context.Context, tenantID string) ([]authorization.Group, error) {
	return nil, nil
}
func (f *fakeAuthzUsecase) AddGroupMember(ctx context.Context, tenantID, groupID, userID string) error {
	return nil
}
func (f *fakeAuthzUsecase) RemoveGroupMember(ctx context.Context, tenantID, groupID, userID string) error {
	return nil
}
func (f *fakeAuthzUsecase) GetGroupMembers(ctx context.Context, tenantID, groupID string) ([]string, error) {
	return nil, nil
}
func (f *fakeAuthzUsecase) GetGroupPermissions(ctx context.Context, tenantID, groupID string) ([]authorization.PolicyRule, error) {
	return nil, nil
}
func (f *fakeAuthzUsecase) SetGroupPermissions(ctx context.Context, tenantID, groupID, groupName string, rules []authorization.PolicyRule, hmacKey []byte) error {
	return nil
}
func (f *fakeAuthzUsecase) HasWildcardAccess(ctx context.Context, tenantID, subjectType, subjectID string) (bool, error) {
	return false, nil
}
func (f *fakeAuthzUsecase) GetEffectivePermissions(ctx context.Context, tenantID, userID string) ([]authorization.PolicyRule, error) {
	return nil, nil
}
func (f *fakeAuthzUsecase) ListRoles(ctx context.Context, tenantID string) ([]authorization.Role, error) {
	return nil, nil
}
func (f *fakeAuthzUsecase) GetRolePermissions(ctx context.Context, tenantID, roleID string) ([]authorization.PolicyRule, error) {
	return nil, nil
}
func (f *fakeAuthzUsecase) SetRolePermissions(ctx context.Context, tenantID, roleID, roleName string, rules []authorization.PolicyRule, hmacKey []byte) error {
	return nil
}
func (f *fakeAuthzUsecase) AssignRoleToUser(ctx context.Context, tenantID, roleID, userID string) error {
	return nil
}
func (f *fakeAuthzUsecase) RemoveRoleFromUser(ctx context.Context, tenantID, roleID, userID string) error {
	return nil
}
func (f *fakeAuthzUsecase) GetRoleMembers(ctx context.Context, tenantID, roleID string) ([]string, error) {
	return nil, nil
}
func (f *fakeAuthzUsecase) GetUserRoleNames(ctx context.Context, tenantID, userID string) ([]string, error) {
	return nil, nil
}
func (f *fakeAuthzUsecase) GetUserGroupNames(ctx context.Context, tenantID, userID string) ([]string, error) {
	return nil, nil
}

var _ authzUC.AuthorizationUsecase = (*fakeAuthzUsecase)(nil)

func newPolicyRequest(t *testing.T, subjectType, subjectID string, rules []authorization.PolicyRule, roles []string) *http.Request {
	t.Helper()
	body, err := json.Marshal(mapPolicyRequest{SubjectID: subjectID, SubjectType: subjectType, Rules: rules})
	if err != nil {
		t.Fatalf("failed to marshal request body: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/policies", strings.NewReader(string(body)))
	ctx := context.WithValue(req.Context(), postgres.TenantIDKey, "tn_1")
	if roles != nil {
		ctx = context.WithValue(ctx, ClaimsKey, &JWTClaims{TenantID: "tn_1", Roles: roles})
	}
	return req.WithContext(ctx)
}

func TestMapPolicy_WildcardRequiresAdminCaller(t *testing.T) {
	wildcardRules := []authorization.PolicyRule{{Effect: "allow", ActionPattern: "*", ResourcePattern: "*"}}

	t.Run("non-admin caller is rejected", func(t *testing.T) {
		fake := &fakeAuthzUsecase{}
		h := &HTTPHandler{authzUC: fake, policyHMACKey: "test-key"}
		req := newPolicyRequest(t, "User", "usr_1", wildcardRules, []string{"tenant:policy:write"})
		rec := httptest.NewRecorder()

		h.MapPolicy(rec, req)

		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403, got %d: %s", rec.Code, rec.Body.String())
		}
		if fake.createPolicyCalls != 0 {
			t.Errorf("expected CreatePolicy not to be called, got %d calls", fake.createPolicyCalls)
		}
	})

	t.Run("caller with no claims at all is rejected", func(t *testing.T) {
		fake := &fakeAuthzUsecase{}
		h := &HTTPHandler{authzUC: fake, policyHMACKey: "test-key"}
		req := newPolicyRequest(t, "User", "usr_1", wildcardRules, nil)
		rec := httptest.NewRecorder()

		h.MapPolicy(rec, req)

		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403, got %d: %s", rec.Code, rec.Body.String())
		}
		if fake.createPolicyCalls != 0 {
			t.Errorf("expected CreatePolicy not to be called")
		}
	})

	for _, adminRole := range []string{"role_tenant_admin", "role_platform_admin", "Platform Owner", "Tenant Admin"} {
		t.Run("admin caller ("+adminRole+") is allowed", func(t *testing.T) {
			fake := &fakeAuthzUsecase{}
			h := &HTTPHandler{authzUC: fake, policyHMACKey: "test-key"}
			req := newPolicyRequest(t, "User", "usr_1", wildcardRules, []string{adminRole})
			rec := httptest.NewRecorder()

			h.MapPolicy(rec, req)

			if rec.Code != http.StatusCreated {
				t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
			}
			if fake.createPolicyCalls != 1 {
				t.Errorf("expected CreatePolicy to be called once, got %d", fake.createPolicyCalls)
			}
		})
	}

	t.Run("non-wildcard policy does not require admin", func(t *testing.T) {
		fake := &fakeAuthzUsecase{}
		h := &HTTPHandler{authzUC: fake, policyHMACKey: "test-key"}
		narrowRules := []authorization.PolicyRule{{Effect: "allow", ActionPattern: "order-management:orders:ship", ResourcePattern: "orders:*"}}
		req := newPolicyRequest(t, "User", "usr_1", narrowRules, []string{"tenant:policy:write"})
		rec := httptest.NewRecorder()

		h.MapPolicy(rec, req)

		if rec.Code != http.StatusCreated {
			t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
		}
		if fake.createPolicyCalls != 1 {
			t.Errorf("expected CreatePolicy to be called once, got %d", fake.createPolicyCalls)
		}
	})

	t.Run("response never includes a signature field (ZN-ADR-018)", func(t *testing.T) {
		fake := &fakeAuthzUsecase{}
		h := &HTTPHandler{authzUC: fake, policyHMACKey: "test-key"}
		req := newPolicyRequest(t, "User", "usr_1", wildcardRules, []string{"role_tenant_admin"})
		rec := httptest.NewRecorder()

		h.MapPolicy(rec, req)

		if strings.Contains(rec.Body.String(), "signature") {
			t.Errorf("SECURITY VIOLATION (ZN-ADR-018): signature field leaked in response: %s", rec.Body.String())
		}
	})

	t.Run("deny-effect wildcard rule does not trigger the admin check", func(t *testing.T) {
		fake := &fakeAuthzUsecase{}
		h := &HTTPHandler{authzUC: fake, policyHMACKey: "test-key"}
		denyRules := []authorization.PolicyRule{{Effect: "deny", ActionPattern: "*", ResourcePattern: "*"}}
		req := newPolicyRequest(t, "User", "usr_1", denyRules, []string{"tenant:policy:write"})
		rec := httptest.NewRecorder()

		h.MapPolicy(rec, req)

		if rec.Code != http.StatusCreated {
			t.Fatalf("expected 201 (deny-wildcard is not a privilege grant), got %d: %s", rec.Code, rec.Body.String())
		}
	})
}

func TestContainsWildcardAllow(t *testing.T) {
	tests := []struct {
		name  string
		rules []authorization.PolicyRule
		want  bool
	}{
		{"empty rules", nil, false},
		{"wildcard allow", []authorization.PolicyRule{{Effect: "allow", ActionPattern: "*", ResourcePattern: "*"}}, true},
		{"wildcard allow uppercase effect", []authorization.PolicyRule{{Effect: "ALLOW", ActionPattern: "*", ResourcePattern: "*"}}, true},
		{"wildcard deny is not a grant", []authorization.PolicyRule{{Effect: "deny", ActionPattern: "*", ResourcePattern: "*"}}, false},
		{"narrow action is not wildcard", []authorization.PolicyRule{{Effect: "allow", ActionPattern: "orders:ship", ResourcePattern: "*"}}, false},
		{"narrow resource is not wildcard", []authorization.PolicyRule{{Effect: "allow", ActionPattern: "*", ResourcePattern: "orders:*"}}, false},
		{"wildcard among other rules", []authorization.PolicyRule{
			{Effect: "allow", ActionPattern: "orders:ship", ResourcePattern: "orders:*"},
			{Effect: "allow", ActionPattern: "*", ResourcePattern: "*"},
		}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := containsWildcardAllow(tt.rules); got != tt.want {
				t.Errorf("containsWildcardAllow(%+v) = %v, want %v", tt.rules, got, tt.want)
			}
		})
	}
}

func TestHasAdminRole(t *testing.T) {
	tests := []struct {
		name  string
		roles []string
		want  bool
	}{
		{"no roles", nil, false},
		{"unrelated role", []string{"tenant:policy:write"}, false},
		{"role_tenant_admin", []string{"role_tenant_admin"}, true},
		{"role_platform_admin", []string{"role_platform_admin"}, true},
		{"Platform Owner", []string{"Platform Owner"}, true},
		{"Tenant Admin", []string{"Tenant Admin"}, true},
		{"admin among other roles", []string{"tenant:policy:write", "role_tenant_admin"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := hasAdminRole(tt.roles); got != tt.want {
				t.Errorf("hasAdminRole(%v) = %v, want %v", tt.roles, got, tt.want)
			}
		})
	}
}
