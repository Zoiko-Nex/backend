package http

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/idempotency"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/config"
	uc "github.com/zoiko/zoikonex/services/billing-invoice/internal/usecase/recurring"
)

const (
	ownTenant   = "10000000-0000-0000-0000-000000000001"
	otherTenant = "20000000-0000-0000-0000-000000000002"
)

// Only a super admin of the platform tenant may name another tenant; a tenant
// that calls its own role "Platform Owner" may not.
func TestActForTenant(t *testing.T) {
	t.Setenv("ALLOW_DEV_JWT", "true")
	verifier, err := NewJWTVerifier("")
	if err != nil {
		t.Fatal(err)
	}
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	var saw string
	h := AuthMiddleware(verifier)(ActForTenant(quiet)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { saw = tenantID(r) })))
	for name, c := range map[string]struct {
		roles    []string
		platform bool
		header   string
		want     string
		status   int
	}{
		"super admin":             {[]string{"role_platform_admin"}, true, otherTenant, otherTenant, 200},
		"super admin, own tenant": {[]string{"role_platform_admin"}, true, "", ownTenant, 200},
		"super admin, bad id":     {[]string{"role_platform_admin"}, true, "x", "", 400},
		"look-alike role":         {[]string{"Platform Owner"}, false, otherTenant, ownTenant, 200},
		"tenant admin":            {[]string{"role_tenant_admin"}, false, otherTenant, ownTenant, 200},
	} {
		saw = ""
		tok, err := verifier.SignToken(JWTClaims{Sub: "u", TenantID: ownTenant, Roles: c.roles, PlatformTenant: c.platform,
			Iat: time.Now().Unix(), Exp: time.Now().Add(time.Minute).Unix()})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodGet, "/v1/bill-runs", nil)
		r.Header.Set("Authorization", "Bearer "+tok)
		r.Header.Set("X-Tenant-ID", c.header)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if saw != c.want || rec.Code != c.status {
			t.Errorf("%s: tenant %q status %d, want %q %d", name, saw, rec.Code, c.want, c.status)
		}
	}
}

// The routes refuse before any storage is touched: the usecase here has none.
func TestMonthlyBillingRouteGuards(t *testing.T) {
	t.Setenv("ALLOW_DEV_JWT", "true")
	verifier, err := NewJWTVerifier("")
	if err != nil {
		t.Fatal(err)
	}
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := NewHTTPServer(config.Config{}, quiet, NewHTTPHandler(quiet, nil), NewRecurringHandler(uc.New(uc.Deps{})), verifier,
		http.NotFoundHandler(), idempotency.NewMemoryStore(time.Hour)).server.Handler
	id := "/v1/invoices/" + otherTenant + "/write-offs"
	for name, c := range map[string]struct {
		path, body, identity string
		roles                []string
		want                 int
		code                 string
	}{
		"a machine writes off":         {id, `{"reason":"x"}`, "Machine", []string{"billing:write"}, 403, "PERSON_REQUIRED"},
		"a reader writes off":          {id, `{"reason":"x"}`, "Human", []string{"billing:read"}, 403, "UNAUTHORIZED"},
		"a machine approves it":        {"/v1/write-offs/" + otherTenant + "/approve", `{}`, "Machine", []string{"billing:write"}, 403, "PERSON_REQUIRED"},
		"a machine corrects it":        {"/v1/write-offs/" + otherTenant + "/correct", `{"reason":"x"}`, "Machine", []string{"billing:write"}, 403, "PERSON_REQUIRED"},
		"not confirmed":                {id, `{"reason":"x"}`, "Human", []string{"billing:write"}, 403, "STEP_UP_REQUIRED"},
		"approval not confirmed":       {"/v1/write-offs/" + otherTenant + "/approve", `{}`, "Human", []string{"billing:write"}, 403, "STEP_UP_REQUIRED"},
		"correction not confirmed":     {"/v1/write-offs/" + otherTenant + "/correct", `{"reason":"x"}`, "Human", []string{"billing:write"}, 403, "STEP_UP_REQUIRED"},
		"staff switch the check off":   {"/v1/write-off-settings", `{"approval_mode":"SINGLE_AUTHORIZED","reason":"x"}`, "Human", []string{"billing:write"}, 403, "UNAUTHORIZED"},
		"a machine asks a refund":      {"/v1/invoices/" + otherTenant + "/refunds", `{"case":"OTHER","reason":"x"}`, "Machine", []string{"billing:write"}, 403, "PERSON_REQUIRED"},
		"a reader asks a refund":       {"/v1/invoices/" + otherTenant + "/refunds", `{"case":"OTHER","reason":"x"}`, "Human", []string{"billing:read"}, 403, "UNAUTHORIZED"},
		"a refund of nothing":          {"/v1/invoices/" + otherTenant + "/refunds", `{"case":"OTHER","reason":"x","amount_minor_units":0}`, "Human", []string{"billing:write"}, 400, "INVALID_INPUT"},
		"a machine approves refund":    {"/v1/bill-refunds/" + otherTenant + "/approve", `{}`, "Machine", []string{"billing:write"}, 403, "PERSON_REQUIRED"},
		"staff write fee rules":        {"/v1/fee-rules", `{}`, "Human", []string{"billing:write"}, 403, "UNAUTHORIZED"},
		"staff publish a fee":          {"/v1/fee-rules/" + otherTenant + "/publish", `{"reason":"x"}`, "Human", []string{"billing:write"}, 403, "UNAUTHORIZED"},
		"a fee with no such type":      {"/v1/fee-rules", `{"brand_id":"` + otherTenant + `","fee_type":"HANDLING","kind":"CHARGE"}`, "Human", []string{"role_tenant_admin"}, 400, "INVALID_INPUT"},
		"staff report a fee event":     {"/v1/fee-events", `{}`, "Human", []string{"role_tenant_admin"}, 403, "FORBIDDEN"},
		"tenant machine reports one":   {"/v1/fee-events", `{}`, "Machine", []string{"platform:billing:fee-event"}, 403, "FORBIDDEN"},
		"a machine waives a fee":       {"/v1/fees/" + otherTenant + "/waive", `{"reason":"x"}`, "Machine", []string{"billing:write"}, 403, "PERSON_REQUIRED"},
		"a machine decides a reversal": {"/v1/payment-reversals/" + otherTenant + "/decide", `{}`, "Machine", []string{"billing:write"}, 403, "PERSON_REQUIRED"},
		"a reversal with no outcome":   {"/v1/payment-reversals/" + otherTenant + "/decide", `{"reason":"x"}`, "Human", []string{"billing:write"}, 400, "INVALID_INPUT"},
		"staff write refund rules":     {"/v1/refund-policies", `{"reason":"x"}`, "Human", []string{"billing:write"}, 403, "UNAUTHORIZED"},
		"staff withdraw the rules":     {"/v1/refund-policies/" + otherTenant + "/withdraw", `{"reason":"x"}`, "Human", []string{"billing:write"}, 403, "UNAUTHORIZED"},
		"admin gives no choice":        {"/v1/write-off-settings", `{"reason":"x"}`, "Human", []string{"role_tenant_admin"}, 400, "INVALID_INPUT"},
		"admin gives no reason":        {"/v1/write-off-settings", `{"approval_mode":"SINGLE_AUTHORIZED","reason":""}`, "Human", []string{"role_tenant_admin"}, 400, "INVALID_INPUT"},
		"reader starts a plan":         {"/v1/subscriptions", `{}`, "Human", []string{"billing:read"}, 403, "UNAUTHORIZED"},
		"machine approves a run":       {"/v1/bill-runs/" + otherTenant + "/approve", `{}`, "Machine", []string{"billing:write"}, 403, "PERSON_REQUIRED"},
		"machine switches it on":       {"/v1/billing-settings", `{"brand_id":"` + otherTenant + `","timezone":"UTC","reason":"x"}`, "Machine", []string{"billing:write"}, 403, "PERSON_REQUIRED"},
		"switched on, not configured":  {"/v1/billing-settings", `{"brand_id":"` + otherTenant + `","timezone":"UTC","enabled":true,"reason":"x"}`, "Human", []string{"billing:write"}, 503, "MONTHLY_BILLING_NOT_CONFIGURED"},
		"a price in the request":       {"/v1/subscriptions", `{"amount_minor_units":1}`, "Human", []string{"billing:write"}, 400, "INVALID_INPUT"},
		"bad id":                       {"/v1/subscriptions/7/suspend", `{"reason":"x"}`, "Human", []string{"billing:write"}, 400, "INVALID_INPUT"},
	} {
		tok, err := verifier.SignToken(JWTClaims{Sub: "u", TenantID: ownTenant, Roles: c.roles, IdentityType: c.identity,
			Iat: time.Now().Unix(), Exp: time.Now().Add(time.Minute).Unix()})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, c.path, strings.NewReader(c.body))
		r.Header.Set("Authorization", "Bearer "+tok)
		r.Header.Set("Idempotency-Key", name)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, r)
		if rec.Code != c.want || !strings.Contains(rec.Body.String(), c.code) {
			t.Errorf("%s: %d %s, want %d %s", name, rec.Code, rec.Body.String(), c.want, c.code)
		}
	}
}
