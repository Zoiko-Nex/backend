package authz

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAllows(t *testing.T) {
	cases := []struct {
		name   string
		roles  []string
		action string
		want   bool
	}{
		{"tenant admin", []string{"role_tenant_admin"}, "fraud:write", true},
		{"platform admin", []string{"role_platform_admin"}, "evidence:write", true},
		{"exact action", []string{"fraud:write"}, "fraud:write", true},
		{"domain wildcard", []string{"fraud:*"}, "fraud:write", true},
		{"case-insensitive", []string{"FRAUD:Write"}, "fraud:write", true},
		{"read does not grant write", []string{"fraud:read"}, "fraud:write", false},
		{"role name mentioning the domain", []string{"fraud-viewer", "Fraud Analyst"}, "fraud:read", false},
		{"other domain wildcard", []string{"billing:*"}, "fraud:read", false},
		{"prefix is segment-anchored", []string{"fraud:*"}, "fraudx:read", false},
		{"no roles", nil, "fraud:read", false},
		{"empty action never passes", []string{"fraud:*"}, "", false},
		{"tenant admin cannot pass a platform action", []string{"role_tenant_admin"}, "platform:admin:write", false},
		{"platform admin passes a platform action", []string{"Platform Owner"}, "platform:admin:write", true},
	}
	for _, c := range cases {
		if got := Allows(c.roles, c.action); got != c.want {
			t.Errorf("%s: Allows(%v, %q) = %v, want %v", c.name, c.roles, c.action, got, c.want)
		}
	}
}

func TestRequireAction(t *testing.T) {
	var roles []string
	h := RequireAction("fraud:write",
		func(*http.Request) []string { return roles },
		func(w http.ResponseWriter, _ *http.Request, _ string) { w.WriteHeader(http.StatusForbidden) },
	)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))

	for _, c := range []struct {
		roles []string
		want  int
	}{{nil, 403}, {[]string{"fraud:read"}, 403}, {[]string{"fraud:write"}, 204}, {[]string{"role_tenant_admin"}, 204}} {
		roles = c.roles
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("POST", "/", nil))
		if rec.Code != c.want {
			t.Errorf("roles %v: status %d, want %d", c.roles, rec.Code, c.want)
		}
	}
}

func TestMethodAction(t *testing.T) {
	for _, c := range []struct{ method, want string }{
		{http.MethodGet, "billing:read"},
		{http.MethodHead, "billing:read"},
		{http.MethodPost, "billing:write"},
		{http.MethodPut, "billing:write"},
		{http.MethodPatch, "billing:write"},
		{http.MethodDelete, "billing:write"},
	} {
		if got := MethodAction("billing", c.method); got != c.want {
			t.Errorf("MethodAction(%s) = %q, want %q", c.method, got, c.want)
		}
	}
	// A read grant does not pass a write route; the domain wildcard passes both.
	if Allows([]string{"billing:read"}, MethodAction("billing", http.MethodPost)) {
		t.Error("billing:read must not pass a write")
	}
	if !Allows([]string{"billing:*"}, MethodAction("billing", http.MethodPost)) {
		t.Error("billing:* must pass a write")
	}
}

// Safe Connections: only a person given the action itself passes.
func TestAllowsExplicit(t *testing.T) {
	const action = "customer:safe-connections:manage"
	cases := []struct {
		roles []string
		want  bool
	}{
		{[]string{"customer:safe-connections:manage"}, true},
		{[]string{" Customer:Safe-Connections:Manage "}, true},
		{[]string{"role_tenant_admin"}, false},
		{[]string{"role_platform_admin"}, false},
		{[]string{"*"}, false},
		{[]string{"customer:*"}, false},
		{[]string{"customer:safe-connections:*"}, false},
		{[]string{"customer:line-protection:manage"}, false},
		{nil, false},
	}
	for _, c := range cases {
		if got := AllowsExplicit(c.roles, action); got != c.want {
			t.Errorf("%v: %v, want %v", c.roles, got, c.want)
		}
	}
	if AllowsExplicit([]string{""}, "") {
		t.Error("an empty action passed")
	}
}

func TestServiceTenant(t *testing.T) {
	const scope, id = "platform:billing:unpaid", "10000000-0000-0000-0000-000000000001"
	for name, c := range map[string]struct {
		platform bool
		identity string
		role     string
		header   string
		tenant   string
		allowed  bool
	}{
		"the service":           {true, "Machine", scope, id, id, true},
		"with its prefix":       {true, "Machine", scope, "ten_" + id, id, true},
		"no tenant named":       {true, "Machine", scope, "", "", true},
		"a person":              {true, "Human", scope, id, "", false},
		"a tenant's own scope":  {false, "Machine", scope, id, "", false},
		"another scope":         {true, "Machine", "platform:tax:decide", id, "", false},
		"a super admin machine": {true, "Machine", "role_platform_admin", id, "", false},
		"a wildcard":            {true, "Machine", "*", id, "", false},
	} {
		if tenant, allowed := ServiceTenant(c.platform, c.identity, []string{c.role}, scope, c.header); tenant != c.tenant || allowed != c.allowed {
			t.Errorf("%s: %q %v", name, tenant, allowed)
		}
	}
}
