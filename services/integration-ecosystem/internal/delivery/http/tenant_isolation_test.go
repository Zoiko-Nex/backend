package http

// Issue #71 at the HTTP boundary: the tenant is the authenticated one, a
// platform admin's X-Tenant-ID override is validated and audited, and another
// tenant's connector answers exactly like a missing one (404, never 403, and
// nothing in the body that says it exists). Synthetic tenants only.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	domconn "zoikonex/integration-ecosystem/internal/domain/connector"
	dommap "zoikonex/integration-ecosystem/internal/domain/mapping"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
	connectorUC "zoikonex/integration-ecosystem/internal/usecase/connector"
	dlqUC "zoikonex/integration-ecosystem/internal/usecase/dlq"
)

const (
	isoTokenTenant = "a1a1a1a1-1111-4111-8111-11111111111a"
	isoTokenBrand  = "a2a2a2a2-2222-4222-8222-22222222222a"
	isoOtherTenant = "b1b1b1b1-1111-4111-8111-11111111111b"
	isoOtherBrand  = "b2b2b2b2-2222-4222-8222-22222222222b"
)

func isoVerifier(t *testing.T) *JWTVerifier {
	t.Helper()
	t.Setenv("ALLOW_DEV_JWT", "true")
	v, err := NewJWTVerifier("")
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func isoToken(t *testing.T, v *JWTVerifier, roles ...string) string {
	t.Helper()
	return isoTokenAs(t, v, false, roles...)
}

// isoTokenAs signs a token whose platform_tenant claim is platformTenant: the
// assertion identity-tenancy makes only for subjects of the platform tenant.
func isoTokenAs(t *testing.T, v *JWTVerifier, platformTenant bool, roles ...string) string {
	t.Helper()
	now := time.Now()
	tok, err := v.SignToken(JWTClaims{
		Sub: "synthetic-operator", TenantID: isoTokenTenant, BrandID: isoTokenBrand,
		Iat: now.Unix(), Nbf: now.Unix(), Exp: now.Add(time.Minute).Unix(), Roles: roles,
		PlatformTenant: platformTenant,
	})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// overrideCall runs one request through AuthMiddleware and reports the tenant
// and brand the handler saw, the response, and the audit log output.
func overrideCall(t *testing.T, v *JWTVerifier, roles []string, headerTenant, headerBrand string) (tenant, brand string, rec *httptest.ResponseRecorder, audit string) {
	t.Helper()
	return overrideCallAs(t, v, false, roles, headerTenant, headerBrand)
}

// overrideCallAs is overrideCall with the token's platform_tenant claim set.
func overrideCallAs(t *testing.T, v *JWTVerifier, platformTenant bool, roles []string, headerTenant, headerBrand string) (tenant, brand string, rec *httptest.ResponseRecorder, audit string) {
	t.Helper()
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	reached := false
	h := AuthMiddleware(v, logger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = true
		tenant, brand = postgres.GetTenantID(r.Context()), postgres.GetBrandID(r.Context())
		w.WriteHeader(http.StatusNoContent)
	}))
	req := httptest.NewRequest(http.MethodGet, "/v1/connectors", nil)
	req.Header.Set("Authorization", "Bearer "+isoTokenAs(t, v, platformTenant, roles...))
	if headerTenant != "" {
		req.Header.Set("X-Tenant-ID", headerTenant)
	}
	if headerBrand != "" {
		req.Header.Set("X-Brand-ID", headerBrand)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if !reached {
		tenant, brand = "", ""
	}
	return tenant, brand, rec, buf.String()
}

func TestTenantHeaderIsIgnoredForAnOrdinaryCaller(t *testing.T) {
	v := isoVerifier(t)
	for _, roles := range [][]string{nil, {"role_tenant_admin"}, {"integration:connector:write"}} {
		tenant, brand, rec, audit := overrideCall(t, v, roles, isoOtherTenant, isoOtherBrand)
		if rec.Code != http.StatusNoContent || tenant != isoTokenTenant || brand != isoTokenBrand {
			t.Fatalf("roles %v with X-Tenant-ID of another tenant: %d, acted as %s/%s; want the token's %s/%s",
				roles, rec.Code, tenant, brand, isoTokenTenant, isoTokenBrand)
		}
		if audit != "" {
			t.Fatalf("roles %v: an ignored header was audited as an override: %s", roles, audit)
		}
		// A malformed header from an ordinary caller is ignored too, not an error.
		tenant, _, rec, _ = overrideCall(t, v, roles, "not-a-uuid", "")
		if rec.Code != http.StatusNoContent || tenant != isoTokenTenant {
			t.Fatalf("roles %v with a malformed header: %d, acted as %s", roles, rec.Code, tenant)
		}
	}
}

func TestPlatformAdminOverrideIsValidatedAndAudited(t *testing.T) {
	v := isoVerifier(t)
	for _, role := range []string{"role_platform_admin", "Platform Owner"} {
		tenant, brand, rec, audit := overrideCallAs(t, v, true, []string{role}, "ten_"+isoOtherTenant, isoOtherBrand)
		if rec.Code != http.StatusNoContent || tenant != isoOtherTenant || brand != isoOtherBrand {
			t.Fatalf("%s override: %d, acted as %s/%s; want %s/%s", role, rec.Code, tenant, brand, isoOtherTenant, isoOtherBrand)
		}
		var entry map[string]any
		if err := json.Unmarshal([]byte(strings.TrimSpace(audit)), &entry); err != nil {
			t.Fatalf("%s override was not audited as one structured entry: %q", role, audit)
		}
		for k, want := range map[string]string{
			"audit_event": "integration.auth.tenant_override", "subject": "synthetic-operator",
			"token_tenant_id": isoTokenTenant, "effective_tenant_id": isoOtherTenant,
			"token_brand_id": isoTokenBrand, "effective_brand_id": isoOtherBrand,
			"method": http.MethodGet, "path": "/v1/connectors",
		} {
			if entry[k] != want {
				t.Fatalf("%s audit %s = %v, want %s (entry %v)", role, k, entry[k], want, entry)
			}
		}
		if strings.Contains(audit, "Bearer") || strings.Contains(audit, "eyJ") {
			t.Fatalf("%s audit entry carries token material: %s", role, audit)
		}

		// Overriding to the token's own tenant is not an override.
		if _, _, rec, audit := overrideCallAs(t, v, true, []string{role}, isoTokenTenant, ""); rec.Code != http.StatusNoContent || audit != "" {
			t.Fatalf("%s naming its own tenant: %d, audit %q", role, rec.Code, audit)
		}
	}
}

func TestPlatformAdminOverrideMustBeAUUID(t *testing.T) {
	v := isoVerifier(t)
	for _, tc := range []struct {
		tenant, brand, code string
	}{
		{"not-a-uuid", "", "INVALID_TENANT_OVERRIDE"},
		{"ten_" + "123", "", "INVALID_TENANT_OVERRIDE"},
		{isoOtherTenant + "' OR '1'='1", "", "INVALID_TENANT_OVERRIDE"},
		{isoOtherTenant, "brand-x", "INVALID_BRAND_OVERRIDE"},
	} {
		tenant, _, rec, audit := overrideCallAs(t, v, true, []string{"role_platform_admin"}, tc.tenant, tc.brand)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), tc.code) {
			t.Fatalf("override %q/%q: %d %s, want 400 %s", tc.tenant, tc.brand, rec.Code, rec.Body, tc.code)
		}
		if tenant != "" || audit != "" {
			t.Fatalf("a refused override reached the handler (%q) or was audited (%q)", tenant, audit)
		}
	}
}

// ─── Connectors: another tenant's connector is a 404 ─────────────────────────

// isoConnectors answers lifecycle calls as the usecase does: a connector of
// another tenant is ErrConnectorNotFound. Other methods panic (nil interface).
type isoConnectors struct {
	connectorUC.ConnectorUsecase
	owner      map[string]string // connector id → tenant
	registered *connectorUC.RegisterConnectorRequest
}

func (c *isoConnectors) check(ctx context.Context, id string) error {
	if c.owner[id] != postgres.GetTenantID(ctx) {
		return connectorUC.ErrConnectorNotFound
	}
	return nil
}
func (c *isoConnectors) ActivateConnector(ctx context.Context, id string) error {
	return c.check(ctx, id)
}
func (c *isoConnectors) SuspendConnector(ctx context.Context, id, _ string) error {
	return c.check(ctx, id)
}
func (c *isoConnectors) ResumeConnector(ctx context.Context, id string) (string, error) {
	return "SANDBOX", c.check(ctx, id)
}
func (c *isoConnectors) SetTimeout(ctx context.Context, id string, _ int, _ string) (*domconn.Connector, error) {
	return &domconn.Connector{ConnectorID: id}, c.check(ctx, id)
}
func (c *isoConnectors) RetireConnector(ctx context.Context, id string) error {
	return c.check(ctx, id)
}
func (c *isoConnectors) RegisterConnector(_ context.Context, req connectorUC.RegisterConnectorRequest) error {
	c.registered = &req
	return nil
}

const (
	isoNexusB   = "b0000000-0000-4000-8000-0000000000b1"
	isoBTB      = "b0000000-0000-4000-8000-0000000000b2"
	isoMissing  = "c0000000-0000-4000-8000-0000000000c1"
	isoNexusOwn = "a0000000-0000-4000-8000-0000000000a1"
)

func isoTenantCtx(tenant string) context.Context {
	return context.WithValue(context.Background(), postgres.TenantIDKey, tenant)
}

func TestAnotherTenantsConnectorLifecycleIsNotFound(t *testing.T) {
	conns := &isoConnectors{owner: map[string]string{isoNexusB: isoOtherTenant, isoBTB: isoOtherTenant, isoNexusOwn: isoTokenTenant}}
	h := &HTTPHandler{logger: slog.New(slog.NewTextHandler(io.Discard, nil)), connectorUsecase: conns}
	routes := map[string]func(http.ResponseWriter, *http.Request){
		"activate": h.ActivateConnector, "suspend": h.SuspendConnector, "retire": h.RetireConnector, "resume": h.ResumeConnector,
	}
	call := func(action, id string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/connectors/"+id+"/"+action, strings.NewReader(`{"reason":"synthetic"}`)).
			WithContext(isoTenantCtx(isoTokenTenant))
		req.SetPathValue("id", id)
		rec := httptest.NewRecorder()
		routes[action](rec, req)
		return rec
	}
	for action := range routes {
		missing := call(action, isoMissing)
		for _, id := range []string{isoNexusB, isoBTB} {
			rec := call(action, id)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s tenant B's connector %s: %d %s, want 404", action, id, rec.Code, rec.Body)
			}
			if strings.Contains(rec.Body.String(), id) || strings.Contains(rec.Body.String(), isoOtherTenant) {
				t.Fatalf("%s 404 body names the connector or tenant: %s", action, rec.Body)
			}
			if bodyCode(t, rec) != bodyCode(t, missing) || missing.Code != rec.Code {
				t.Fatalf("%s: another tenant's connector (%d %s) answers differently from a missing one (%d %s)",
					action, rec.Code, rec.Body, missing.Code, missing.Body)
			}
		}
		if rec := call(action, isoNexusOwn); rec.Code != http.StatusOK {
			t.Fatalf("%s own connector: %d %s", action, rec.Code, rec.Body)
		}
	}
}

func bodyCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var env struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &env)
	return env.Code + "|" + env.Message
}

// A vault path in the registration body is never used: the stored path is the
// placeholder derived from the authenticated tenant, so a connector cannot be
// aimed at another tenant's secrets (credentials are only bound to the derived
// path at onboarding).
func TestRegistrationIgnoresACallerSuppliedVaultPath(t *testing.T) {
	conns := &isoConnectors{}
	h := &HTTPHandler{logger: slog.New(slog.NewTextHandler(io.Discard, nil)), connectorUsecase: conns}
	foreign := "zoikonex/tenants/" + isoOtherTenant + "/connectors/" + isoNexusB + "/production"
	rec := httptest.NewRecorder()
	h.RegisterConnector(rec, registerRequest(isoTenantCtx(isoTokenTenant),
		`{"connector_name":"synthetic","provider_name":"nexus","connector_type":"MVNE_PLATFORM","auth_type":"JWT_PASSWORD_GRANT","vault_credential_path":"`+foreign+`"}`))
	if rec.Code >= 300 || conns.registered == nil {
		t.Fatalf("register: %d %s", rec.Code, rec.Body)
	}
	got := conns.registered
	if got.TenantID != isoTokenTenant || got.VaultCredentialPath == foreign ||
		!strings.HasPrefix(got.VaultCredentialPath, "zoikonex/pending/tenants/"+isoTokenTenant+"/connectors/") {
		t.Fatalf("registered tenant %s path %q; want the caller's pending placeholder", got.TenantID, got.VaultCredentialPath)
	}
}

// ─── Mappings: D2 and D3 status codes ─────────────────────────────────────────

// isoMappings creates definitions as the repository does: only on the caller's
// own connector, and a name+version unique per tenant.
type isoMappings struct {
	dommap.Repository
	owner   map[string]string
	taken   map[string]bool // tenant|name|version
	created int
}

func (m *isoMappings) CreateDefinition(ctx context.Context, d dommap.Definition) (*dommap.Definition, error) {
	tenant := postgres.GetTenantID(ctx)
	if m.owner[d.ConnectorID] != tenant {
		return nil, dommap.ErrConnectorNotFound
	}
	k := tenant + "|" + d.Name + "|" + d.Version
	if m.taken[k] {
		return nil, dommap.ErrVersionExists
	}
	m.taken[k] = true
	m.created++
	d.TenantID = tenant
	return &d, nil
}

func TestMappingCreationOnAnotherTenantsConnectorIsNotFound(t *testing.T) {
	maps := &isoMappings{owner: map[string]string{isoNexusB: isoOtherTenant, isoBTB: isoOtherTenant, isoNexusOwn: isoTokenTenant}, taken: map[string]bool{}}
	h := &HTTPHandler{logger: slog.New(slog.NewTextHandler(io.Discard, nil)), mappings: maps}
	create := func(tenant, connectorID string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/connectors/"+connectorID+"/mappings",
			strings.NewReader(`{"mapping_name":"plan-map","version":"1"}`)).WithContext(isoTenantCtx(tenant))
		req.SetPathValue("id", connectorID)
		rec := httptest.NewRecorder()
		h.CreateMappingDefinition(rec, req)
		return rec
	}
	missing := create(isoTokenTenant, isoMissing)
	for _, id := range []string{isoNexusB, isoBTB} {
		rec := create(isoTokenTenant, id)
		if rec.Code != http.StatusNotFound || bodyCode(t, rec) != bodyCode(t, missing) {
			t.Fatalf("mapping on tenant B's connector %s: %d %s; want the same 404 as a missing connector (%d %s)",
				id, rec.Code, rec.Body, missing.Code, missing.Body)
		}
		if strings.Contains(rec.Body.String(), id) {
			t.Fatalf("404 body names the connector: %s", rec.Body)
		}
	}
	if maps.created != 0 {
		t.Fatalf("%d mappings were created by refused requests", maps.created)
	}
	// Same name and version: allowed for each tenant, a 409 only within one.
	if rec := create(isoTokenTenant, isoNexusOwn); rec.Code != http.StatusCreated {
		t.Fatalf("own mapping: %d %s", rec.Code, rec.Body)
	}
	if rec := create(isoOtherTenant, isoNexusB); rec.Code != http.StatusCreated {
		t.Fatalf("tenant B's mapping with the same name and version: %d %s", rec.Code, rec.Body)
	}
	if rec := create(isoTokenTenant, isoNexusOwn); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "MAPPING_VERSION_EXISTS") {
		t.Fatalf("same tenant, same version: %d %s, want 409 MAPPING_VERSION_EXISTS", rec.Code, rec.Body)
	}
}

// ─── Security review: DLQ body connector and the override role list ─────────

func (c *isoConnectors) GetConnector(ctx context.Context, id string) (*domconn.Connector, error) {
	if c.owner[id] == "" || c.owner[id] != postgres.GetTenantID(ctx) {
		return nil, nil
	}
	return &domconn.Connector{ConnectorID: id, TenantID: c.owner[id]}, nil
}

// isoDLQ records what reached the DLQ usecase. Other methods panic.
type isoDLQ struct {
	dlqUC.DLQUsecase
	enqueued []dlqUC.EnqueueRequest
}

func (d *isoDLQ) EnqueueRecord(_ context.Context, req dlqUC.EnqueueRequest) error {
	d.enqueued = append(d.enqueued, req)
	return nil
}

// POST /v1/dlq takes connector_id from the body. A connector of another
// tenant is refused exactly like one that does not exist, before anything is
// written: the record would otherwise be filed under the caller's tenant
// while naming the other tenant's connector.
func TestDLQEnqueueNamingAnotherTenantsConnectorIsNotFound(t *testing.T) {
	conns := &isoConnectors{owner: map[string]string{isoNexusB: isoOtherTenant, isoBTB: isoOtherTenant, isoNexusOwn: isoTokenTenant}}
	dlq := &isoDLQ{}
	h := &HTTPHandler{logger: slog.New(slog.NewTextHandler(io.Discard, nil)), connectorUsecase: conns, dlqUsecase: dlq}
	enqueue := func(connectorID string) *httptest.ResponseRecorder {
		body := `{"connector_id":"` + connectorID + `","event_type":"SyntheticFailure","payload_json":"{\"synthetic\":true}","failure_reason":"synthetic"}`
		req := httptest.NewRequest(http.MethodPost, "/v1/dlq", strings.NewReader(body)).WithContext(isoTenantCtx(isoTokenTenant))
		rec := httptest.NewRecorder()
		h.EnqueueDLQ(rec, req)
		return rec
	}
	missing := enqueue(isoMissing)
	if missing.Code != http.StatusNotFound {
		t.Fatalf("a connector that does not exist: %d %s, want 404", missing.Code, missing.Body)
	}
	for _, id := range []string{isoNexusB, isoBTB, "not-a-uuid"} {
		rec := enqueue(id)
		if rec.Code != missing.Code || bodyCode(t, rec) != bodyCode(t, missing) {
			t.Fatalf("connector %s: %d %s, want the same answer as a missing connector (%d %s)",
				id, rec.Code, rec.Body, missing.Code, missing.Body)
		}
		if strings.Contains(rec.Body.String(), isoOtherTenant) {
			t.Fatalf("the refusal names the other tenant: %s", rec.Body)
		}
	}
	if len(dlq.enqueued) != 0 {
		t.Fatalf("refused requests reached the DLQ: %+v", dlq.enqueued)
	}
	// Positive control: the caller's own connector is enqueued under its tenant.
	if rec := enqueue(isoNexusOwn); rec.Code != http.StatusCreated {
		t.Fatalf("own connector: %d %s", rec.Code, rec.Body)
	}
	if len(dlq.enqueued) != 1 || dlq.enqueued[0].ConnectorID != isoNexusOwn || dlq.enqueued[0].TenantID != isoTokenTenant {
		t.Fatalf("own connector enqueued as %+v", dlq.enqueued)
	}
}

// identity-tenancy puts a user's assigned role names into the roles claim, and
// a tenant administrator may create a role with any name. super_admin is not a
// claim identity-tenancy issues for platform access (the bootstrap super-admin
// is issued role_platform_admin), and no other service treats it as one, so a
// role merely named super_admin in a customer tenant must not move the caller
// into another tenant.
func TestARoleNamedSuperAdminCannotOverrideTheTenant(t *testing.T) {
	v := isoVerifier(t)
	tenant, brand, rec, audit := overrideCallAs(t, v, true, []string{"super_admin"}, isoOtherTenant, isoOtherBrand)
	if rec.Code != http.StatusNoContent || tenant != isoTokenTenant || brand != isoTokenBrand {
		t.Fatalf("super_admin with X-Tenant-ID of another tenant: %d, acted as %s/%s; want the token's %s/%s",
			rec.Code, tenant, brand, isoTokenTenant, isoTokenBrand)
	}
	if audit != "" {
		t.Fatalf("an ignored header was audited as an override: %s", audit)
	}
}
