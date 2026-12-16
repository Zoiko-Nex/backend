package http

// Privilege escalation through the roles claim. Every service grants platform
// or tenant-admin authority to fixed strings in "roles" (role_platform_admin,
// "Platform Owner", role_tenant_admin, "Tenant Admin"; IE also used to honour
// super_admin), and platform: scopes gate tenant provisioning. The claim is
// built from a user's role names and allow-rule action patterns, and from a
// client credential's allowed scopes — all of which a tenant administrator
// controls. Outside the platform tenant none of those strings may reach a
// token; inside it they are the platform's own, and are kept. Tokens also say,
// from identity-tenancy's own lookup and never from a role name, whether the
// subject belongs to the platform tenant.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"zoikonex/identity-tenancy/internal/domain/authorization"
	"zoikonex/identity-tenancy/internal/domain/tenant"
	"zoikonex/identity-tenancy/internal/domain/user"
	authzUC "zoikonex/identity-tenancy/internal/usecase/authorization"
	tenantUC "zoikonex/identity-tenancy/internal/usecase/tenant"
)

const (
	escPlatformTenant = "0f0f0f0f-0000-4000-8000-00000000000f"
	escCustomerTenant = "c0c0c0c0-0000-4000-8000-00000000000c"
	escPlatformSuffix = "platform.zoikonex.io"
)

// escTenants resolves the platform tenant by its domain suffix, as the real
// tenant usecase does. Other methods panic (nil interface).
type escTenants struct{ tenantUC.TenantUsecase }

func (escTenants) ResolveTenantByDomain(_ context.Context, domain string) (*tenant.Tenant, error) {
	if domain == escPlatformSuffix {
		return &tenant.Tenant{ID: escPlatformTenant}, nil
	}
	return nil, nil
}

// escAuthz answers role derivation. Other methods panic (nil interface).
type escAuthz struct {
	authzUC.AuthorizationUsecase
	wildcard  bool
	roleNames []string
	rules     []authorization.PolicyRule
}

func (a *escAuthz) HasWildcardAccess(context.Context, string, string, string) (bool, error) {
	return a.wildcard, nil
}
func (a *escAuthz) GetUserRoleNames(context.Context, string, string) ([]string, error) {
	return a.roleNames, nil
}
func (a *escAuthz) GetEffectivePermissions(context.Context, string, string) ([]authorization.PolicyRule, error) {
	return a.rules, nil
}

// Everything a tenant administrator can put into the claim that would grant
// more than the tenant's own, ordinary access.
var escForgedRoleNames = []string{"role_platform_admin", "Platform Owner", "super_admin", "role_tenant_admin", "Tenant Admin"}

var escForgedRules = []authorization.PolicyRule{
	{Effect: "allow", ActionPattern: "role_platform_admin", ResourcePattern: "x"},
	{Effect: "allow", ActionPattern: "Platform Owner", ResourcePattern: "x"},
	{Effect: "allow", ActionPattern: "*", ResourcePattern: "x"}, // satisfies every scope, platform: included
	{Effect: "allow", ActionPattern: "platform:admin:write", ResourcePattern: "*"},
	{Effect: "allow", ActionPattern: "platform:*", ResourcePattern: "*"},
	{Effect: "allow", ActionPattern: "PLATFORM:admin:read", ResourcePattern: "*"},
}

func escHandler(authz *escAuthz) *HTTPHandler {
	return &HTTPHandler{authzUC: authz, tenantUC: escTenants{}, platformDomainSuffix: escPlatformSuffix,
		logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func sorted(s []string) []string {
	out := append([]string(nil), s...)
	sort.Strings(out)
	return out
}

func TestCustomerTenantRolesClaimCarriesNoPrivilegedIdentifier(t *testing.T) {
	authz := &escAuthz{
		roleNames: append([]string{"billing-viewer"}, escForgedRoleNames...),
		rules:     append([]authorization.PolicyRule{{Effect: "allow", ActionPattern: "tenant:user:read", ResourcePattern: "*"}}, escForgedRules...),
	}
	got := escHandler(authz).deriveRoles(context.Background(), escCustomerTenant, "u1")
	want := []string{"billing-viewer", "tenant:user:read"}
	if strings.Join(sorted(got), ",") != strings.Join(want, ",") {
		t.Fatalf("customer-tenant roles claim = %v, want only %v", got, want)
	}
}

func TestPlatformTenantRolesClaimIsUnchanged(t *testing.T) {
	authz := &escAuthz{
		roleNames: []string{"Platform Owner", "super_admin"},
		rules:     []authorization.PolicyRule{{Effect: "allow", ActionPattern: "platform:admin:read", ResourcePattern: "*"}},
	}
	got := escHandler(authz).deriveRoles(context.Background(), escPlatformTenant, "u1")
	want := []string{"Platform Owner", "platform:admin:read", "super_admin"}
	if strings.Join(sorted(got), ",") != strings.Join(want, ",") {
		t.Fatalf("platform-tenant roles claim = %v, want %v", got, want)
	}
}

func TestWildcardHoldersKeepTheirDerivedAdminClaim(t *testing.T) {
	h := escHandler(&escAuthz{wildcard: true})
	if got := h.deriveRoles(context.Background(), escPlatformTenant, "u1"); len(got) != 1 || got[0] != "role_platform_admin" {
		t.Fatalf("platform wildcard holder: %v, want [role_platform_admin]", got)
	}
	if got := h.deriveRoles(context.Background(), escCustomerTenant, "u1"); len(got) != 1 || got[0] != "role_tenant_admin" {
		t.Fatalf("customer wildcard holder: %v, want [role_tenant_admin]", got)
	}
}

// ─── Client credentials ──────────────────────────────────────────────────────

type escServiceAccounts struct {
	user.ServiceAccountRepository
	client *user.ClientCredential
	sa     *user.ServiceAccount
}

func (s *escServiceAccounts) GetClientByID(_ context.Context, id string) (*user.ClientCredential, error) {
	if s.client != nil && s.client.ClientID == id {
		return s.client, nil
	}
	return nil, nil
}
func (s *escServiceAccounts) GetByID(_ context.Context, id string) (*user.ServiceAccount, error) {
	if s.sa != nil && s.sa.ID == id {
		return s.sa, nil
	}
	return nil, nil
}

// clientToken runs the client_credentials grant and returns the issued
// token's claims as JSON, so absent fields are visible as absent.
func clientToken(t *testing.T, tenantID string, scopes []string) map[string]any {
	t.Helper()
	jwtm, err := NewJWTManager()
	if err != nil {
		t.Fatal(err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("synthetic-secret"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	h := escHandler(&escAuthz{})
	h.jwtManager = jwtm
	h.saRepo = &escServiceAccounts{
		client: &user.ClientCredential{ID: "cc1", ServiceAccountID: "sa1", ClientID: "client-1", ClientSecretHash: string(hash), AllowedScopes: scopes},
		sa:     &user.ServiceAccount{ID: "sa1", TenantID: tenantID, BrandID: "b1", TechnicalName: "worker"},
	}
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {"client-1"}, "client_secret": {"synthetic-secret"}}
	req := httptest.NewRequest(http.MethodPost, "/oauth/v1/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.TokenExchange(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("client_credentials: %d %s", rec.Code, rec.Body)
	}
	var body struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if _, err := jwtm.VerifyToken(body.AccessToken); err != nil {
		t.Fatalf("issued token does not verify: %v", err)
	}
	parts := strings.Split(body.AccessToken, ".")
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	claims := map[string]any{}
	if err := json.Unmarshal(raw, &claims); err != nil {
		t.Fatal(err)
	}
	return claims
}

func claimRoles(c map[string]any) []string {
	var out []string
	list, _ := c["roles"].([]any)
	for _, r := range list {
		s, _ := r.(string)
		out = append(out, s)
	}
	return out
}

func TestClientCredentialsCannotInjectPlatformPrivileges(t *testing.T) {
	scopes := []string{"integration:dlq:write", "role_platform_admin", "Platform Owner", "super_admin",
		"Tenant Admin", "platform:admin:write", "platform:*", "*"}
	claims := clientToken(t, escCustomerTenant, scopes)
	if got := claimRoles(claims); strings.Join(got, ",") != "integration:dlq:write" {
		t.Fatalf("customer-tenant client token roles = %v, want [integration:dlq:write]", got)
	}
	if v, ok := claims["platform_tenant"]; ok && v != false {
		t.Fatalf("customer-tenant client token claims the platform tenant: %v", v)
	}
}

func TestPlatformClientCredentialsKeepTheirScopesAndIdentity(t *testing.T) {
	claims := clientToken(t, escPlatformTenant, []string{"role_platform_admin", "platform:admin:read"})
	if got := claimRoles(claims); strings.Join(got, ",") != "role_platform_admin,platform:admin:read" {
		t.Fatalf("platform client token roles = %v", got)
	}
	if claims["platform_tenant"] != true {
		t.Fatalf("platform client token does not carry platform_tenant: %v", claims)
	}
}

// A tenant user holding tenant:policy:write must not be able to put a
// privileged identifier into anyone's roles claim through a rule action. The
// refusal happens before the policy is stored.
func TestMapPolicyRefusesAPlatformLevelAction(t *testing.T) {
	for _, action := range []string{"role_platform_admin", "Platform Owner", "super_admin", "role_tenant_admin", "Tenant Admin", "platform:admin:write"} {
		fake := &fakeAuthzUsecase{}
		h := &HTTPHandler{authzUC: fake, policyHMACKey: "test-key"}
		req := newPolicyRequest(t, "User", "usr_1",
			[]authorization.PolicyRule{{Effect: "allow", ActionPattern: action, ResourcePattern: "orders:*"}},
			[]string{"tenant:policy:write"})
		rec := httptest.NewRecorder()
		h.MapPolicy(rec, req)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "PLATFORM_ACTION_NOT_ALLOWED") || fake.createPolicyCalls != 0 {
			t.Errorf("rule action %q: got %d %s (%d stored), want 403 PLATFORM_ACTION_NOT_ALLOWED and nothing stored",
				action, rec.Code, rec.Body.String(), fake.createPolicyCalls)
		}
	}
	// Positive control: an ordinary rule is still mapped.
	fake := &fakeAuthzUsecase{}
	h := &HTTPHandler{authzUC: fake, policyHMACKey: "test-key"}
	req := newPolicyRequest(t, "User", "usr_1",
		[]authorization.PolicyRule{{Effect: "allow", ActionPattern: "tenant:user:read", ResourcePattern: "*"}},
		[]string{"tenant:policy:write"})
	rec := httptest.NewRecorder()
	h.MapPolicy(rec, req)
	if rec.Code != http.StatusCreated || fake.createPolicyCalls != 1 {
		t.Fatalf("ordinary rule: got %d %s, want 201", rec.Code, rec.Body.String())
	}
}
