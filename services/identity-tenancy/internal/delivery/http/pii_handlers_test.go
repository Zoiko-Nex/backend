package http

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"zoikonex/identity-tenancy/internal/config"
)

func piiRequest(t *testing.T, claims JWTClaims, method, path, tenant string) *httptest.ResponseRecorder {
	t.Helper()
	jm, err := NewJWTManager()
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := NewHTTPServer(config.Config{}, logger, &HTTPHandler{logger: logger, jwtManager: jm}, jm, http.NotFoundHandler())
	claims.Exp = time.Now().Add(time.Minute).Unix()
	token, err := jm.SignToken(claims)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(method, path, strings.NewReader(`{}`))
	r.Header.Set("Authorization", "Bearer "+token)
	if tenant != "" {
		r.Header.Set("X-Tenant-ID", tenant)
	}
	w := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(w, r)
	return w
}

// Only a service account of the platform tenant, holding exactly the scope,
// reaches the vault. 503 here means "admitted, but no vault is set up".
func TestPIIVaultAdmitsOnlyAPlatformServiceWithTheScope(t *testing.T) {
	const tenant, tok = "aaaaaaaa-0000-4000-8000-000000000001", "/v1/pii/bbbbbbbb-0000-4000-8000-000000000001"
	svc := func(scopes ...string) JWTClaims {
		return JWTClaims{Sub: "s", IdentityType: "Machine", PlatformTenant: true, Roles: scopes}
	}
	human := svc("platform:pii:read:billing")
	human.IdentityType = "Human"
	tenantSvc := svc("platform:pii:read:billing")
	tenantSvc.PlatformTenant = false
	for name, c := range map[string]struct {
		claims       JWTClaims
		method, path string
		tenant       string
		want         int
	}{
		"right scope":            {svc("platform:pii:read:billing"), "GET", tok + "?purpose=billing", tenant, 503},
		"scope of other purpose": {svc("platform:pii:read:billing"), "GET", tok + "?purpose=kyc", tenant, 403},
		"no purpose":             {svc("platform:pii:read:billing"), "GET", tok, tenant, 403},
		"wildcard is not enough": {svc("platform:*", "*"), "GET", tok + "?purpose=billing", tenant, 403},
		"platform admin":         {svc("role_platform_admin"), "GET", tok + "?purpose=billing", tenant, 403},
		"a person":               {human, "GET", tok + "?purpose=billing", tenant, 403},
		"a tenant's own service": {tenantSvc, "GET", tok + "?purpose=billing", tenant, 403},
		"no tenant named":        {svc("platform:pii:read:billing"), "GET", tok + "?purpose=billing", "", 400},
		"store":                  {svc("platform:pii:store"), "POST", "/v1/pii/store", tenant, 503},
		"reader cannot store":    {svc("platform:pii:read:billing"), "POST", "/v1/pii/store", tenant, 403},
		"storer cannot erase":    {svc("platform:pii:store"), "DELETE", tok, tenant, 403},
		"search":                 {svc("platform:pii:search"), "POST", "/v1/pii/search", tenant, 503},
		"storer cannot search":   {svc("platform:pii:store"), "POST", "/v1/pii/search", tenant, 403},
		"erase":                  {svc("platform:pii:erase"), "DELETE", tok, tenant, 503},
	} {
		w := piiRequest(t, c.claims, c.method, c.path, c.tenant)
		if w.Code != c.want {
			t.Errorf("%s: %d %s, want %d", name, w.Code, w.Body, c.want)
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: the answer may be cached", name)
		}
	}
}
