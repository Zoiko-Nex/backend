package providergateway

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	stripeadapter "zoikonex/integration-ecosystem/internal/adapter/stripe"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
)

// Brand routing — issue #66 (MVNO multi-provider routing).
//
// Properties under test:
//   - Two providers may serve one capability for one tenant; each brand reaches
//     its own connector.
//   - A brand's own connector beats a brand authorization, which beats the
//     tenant-wide default (a connector with no brand).
//   - An authorization only routes while it is active and unexpired.
//   - Duplicates at the deciding step are refused, never resolved by list order.
//   - A single candidate is used exactly as before routing existed.
//   - Routing never crosses tenants, and never weakens the ACTIVE + UAT rule.

const (
	brandA   = "a0000000-0000-0000-0000-00000000000a"
	brandB   = "b0000000-0000-0000-0000-00000000000b"
	brandSub = "c0000000-0000-0000-0000-00000000000c"
	brandNew = "d0000000-0000-0000-0000-00000000000d"
)

// renamedAdapter is the Stripe adapter answering for another provider name, so
// two payment providers can be registered without a second real adapter.
type renamedAdapter struct {
	pc.Adapter
	name string
}

func (r renamedAdapter) Provider() string { return r.name }

type grant struct {
	active  bool
	expires time.Time // zero: no expiry
}

// fakeBrandAuths mirrors the repository's Authorized semantics: active and not
// expired on the given day.
type fakeBrandAuths struct {
	grants map[string]map[string]grant // connector -> brand -> grant
	err    error
	calls  int
}

func (f *fakeBrandAuths) Authorized(_ context.Context, connectorID, brandID string, on time.Time) (bool, error) {
	f.calls++
	if f.err != nil {
		return false, f.err
	}
	g, ok := f.grants[connectorID][brandID]
	if !ok || !g.active {
		return false, nil
	}
	return g.expires.IsZero() || !on.After(g.expires), nil
}

func (f *fakeBrandAuths) List(context.Context, string) ([]guardrail.BrandAuthorization, error) {
	return nil, nil
}
func (f *fakeBrandAuths) Add(context.Context, string, string, guardrail.BrandAuthorization) (*guardrail.BrandAuthorization, error) {
	return nil, errors.New("not used")
}
func (f *fakeBrandAuths) Revoke(context.Context, string, string, string) error {
	return errors.New("not used")
}

func payConn(id, provider, brand string) connector.Connector {
	c := stripeConnector(id)
	c.ProviderName = provider
	c.ConnectorName = provider + "-" + id
	c.BrandID = brand
	c.VaultCredentialPath = "zoikonex/tenants/t/connectors/" + id + "/production"
	return c
}

type routingHarness struct {
	gw      Usecase
	invoker *fakeInvoker
	logs    *bytes.Buffer
}

func newRoutingHarness(t *testing.T, rows []connector.Connector, opts ...Option) *routingHarness {
	t.Helper()
	registry := pc.NewRegistry()
	if err := registry.Register(stripeadapter.New()); err != nil {
		t.Fatalf("register stripe: %v", err)
	}
	if err := registry.Register(renamedAdapter{Adapter: stripeadapter.New(), name: "adyen"}); err != nil {
		t.Fatalf("register adyen: %v", err)
	}
	h := &routingHarness{invoker: &fakeInvoker{result: providerOK(requiresCaptureBody)}, logs: &bytes.Buffer{}}
	logger := slog.New(slog.NewTextHandler(h.logs, nil))
	h.gw = NewUsecase(&fakeConnectors{rows: rows}, registry, h.invoker, logger, opts...)
	return h
}

func brandCtx(tenant, brand string) context.Context {
	ctx := context.WithValue(context.Background(), postgres.TenantIDKey, tenant)
	return context.WithValue(ctx, postgres.BrandIDKey, brand)
}

// authorizeAs runs one authorization and returns the connector it reached.
func (h *routingHarness) authorizeAs(t *testing.T, ctx context.Context) (string, *Result) {
	t.Helper()
	before := len(h.invoker.gotRequests)
	res, err := h.gw.Authorize(ctx, authorizeRequest())
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	if len(h.invoker.gotRequests) != before+1 {
		t.Fatalf("expected exactly one provider call, got %d", len(h.invoker.gotRequests)-before)
	}
	return h.invoker.gotRequests[before].ConnectorID, res
}

func (h *routingHarness) assertAmbiguous(t *testing.T, ctx context.Context) *pc.Error {
	t.Helper()
	before := len(h.invoker.gotRequests)
	_, err := h.gw.Authorize(ctx, authorizeRequest())
	canonical := assertCode(t, err, pc.ErrCodeUnsupported)
	if !strings.Contains(canonical.Message, ErrAmbiguousProvider.Error()) {
		t.Errorf("message %q does not report the ambiguity", canonical.Message)
	}
	if len(h.invoker.gotRequests) != before {
		t.Error("an ambiguous resolution reached a provider")
	}
	return canonical
}

// ─── two providers, one capability ───────────────────────────────────────────

func TestTwoProvidersOnDifferentBrandsRouteByBrand(t *testing.T) {
	h := newRoutingHarness(t, []connector.Connector{
		payConn("conn-a", "stripe", brandA),
		payConn("conn-b", "adyen", brandB),
	})

	got, res := h.authorizeAs(t, brandCtx(testTenant, brandA))
	if got != "conn-a" || res.Provider != "stripe" {
		t.Errorf("brand A reached %s/%s, want conn-a/stripe", got, res.Provider)
	}
	got, res = h.authorizeAs(t, brandCtx(testTenant, brandB))
	if got != "conn-b" || res.Provider != "adyen" {
		t.Errorf("brand B reached %s/%s, want conn-b/adyen", got, res.Provider)
	}
}

func TestBrandMatchIsCaseInsensitive(t *testing.T) {
	h := newRoutingHarness(t, []connector.Connector{
		payConn("conn-a", "stripe", brandA),
		payConn("conn-b", "adyen", brandB),
	})
	if got, _ := h.authorizeAs(t, brandCtx(testTenant, strings.ToUpper(brandB))); got != "conn-b" {
		t.Errorf("upper-case brand B reached %s", got)
	}
}

// ─── precedence: brand > authorization > tenant default ──────────────────────

func TestBrandSpecificConnectorTakesPrecedenceOverTenantDefault(t *testing.T) {
	h := newRoutingHarness(t, []connector.Connector{
		payConn("conn-default", "stripe", ""),
		payConn("conn-b", "adyen", brandB),
	})

	if got, _ := h.authorizeAs(t, brandCtx(testTenant, brandB)); got != "conn-b" {
		t.Errorf("brand B reached %s, want its own connector", got)
	}
	for name, brand := range map[string]string{
		"other brand": brandNew,
		"no brand":    "",
		"zero brand":  zeroBrand,
	} {
		if got, _ := h.authorizeAs(t, brandCtx(testTenant, brand)); got != "conn-default" {
			t.Errorf("%s reached %s, want the tenant default", name, got)
		}
	}
}

func TestZeroUUIDConnectorIsTheTenantDefault(t *testing.T) {
	h := newRoutingHarness(t, []connector.Connector{
		payConn("conn-default", "stripe", zeroBrand),
		payConn("conn-b", "adyen", brandB),
	})
	if got, _ := h.authorizeAs(t, brandCtx(testTenant, brandNew)); got != "conn-default" {
		t.Errorf("reached %s, want the zero-brand default", got)
	}
}

func TestBrandMatchBeatsBrandAuthorization(t *testing.T) {
	auths := &fakeBrandAuths{grants: map[string]map[string]grant{
		"conn-a": {brandB: {active: true}},
	}}
	h := newRoutingHarness(t, []connector.Connector{
		payConn("conn-a", "stripe", brandA),
		payConn("conn-b", "adyen", brandB),
	}, WithBrandAuthorizations(auths))

	if got, _ := h.authorizeAs(t, brandCtx(testTenant, brandB)); got != "conn-b" {
		t.Errorf("brand B reached %s, want its own connector over an authorization", got)
	}
}

// ─── brand authorizations ────────────────────────────────────────────────────

func TestAuthorizedSubBrandRoutesToTheParentBrandsConnector(t *testing.T) {
	auths := &fakeBrandAuths{grants: map[string]map[string]grant{
		"conn-b": {brandSub: {active: true, expires: time.Now().Add(48 * time.Hour)}},
	}}
	h := newRoutingHarness(t, []connector.Connector{
		payConn("conn-a", "stripe", brandA),
		payConn("conn-b", "adyen", brandB),
		payConn("conn-default", "stripe", ""),
	}, WithBrandAuthorizations(auths))

	got, res := h.authorizeAs(t, brandCtx(testTenant, brandSub))
	if got != "conn-b" || res.Provider != "adyen" {
		t.Errorf("authorised sub-brand reached %s/%s, want conn-b/adyen", got, res.Provider)
	}
	if !strings.Contains(h.logs.String(), "selection_method="+selectedBrandAuthorization) {
		t.Errorf("audit log does not record the authorization route:\n%s", h.logs.String())
	}
}

func TestExpiredOrRevokedAuthorizationDoesNotRoute(t *testing.T) {
	cases := map[string]grant{
		"expired": {active: true, expires: time.Now().Add(-48 * time.Hour)},
		"revoked": {active: false},
	}
	for name, g := range cases {
		t.Run(name, func(t *testing.T) {
			auths := &fakeBrandAuths{grants: map[string]map[string]grant{"conn-b": {brandSub: g}}}
			rows := []connector.Connector{
				payConn("conn-a", "stripe", brandA),
				payConn("conn-b", "adyen", brandB),
			}

			// No default: nothing else can serve the sub-brand, so it is refused.
			h := newRoutingHarness(t, rows, WithBrandAuthorizations(auths))
			h.assertAmbiguous(t, brandCtx(testTenant, brandSub))

			// With a default: the sub-brand falls back to it, never to conn-b.
			h = newRoutingHarness(t, append(rows, payConn("conn-default", "stripe", "")),
				WithBrandAuthorizations(auths))
			if got, _ := h.authorizeAs(t, brandCtx(testTenant, brandSub)); got != "conn-default" {
				t.Errorf("%s authorization routed to %s", name, got)
			}
		})
	}
}

func TestWithoutABrandAuthorizationRepositoryThatStepIsSkipped(t *testing.T) {
	h := newRoutingHarness(t, []connector.Connector{
		payConn("conn-a", "stripe", brandA),
		payConn("conn-b", "adyen", brandB),
	})
	h.assertAmbiguous(t, brandCtx(testTenant, brandSub))
}

func TestBrandAuthorizationLookupFailureFailsClosed(t *testing.T) {
	auths := &fakeBrandAuths{err: errors.New("db unavailable")}
	h := newRoutingHarness(t, []connector.Connector{
		payConn("conn-a", "stripe", brandA),
		payConn("conn-default", "stripe", ""),
	}, WithBrandAuthorizations(auths))

	_, err := h.gw.Authorize(brandCtx(testTenant, brandSub), authorizeRequest())
	if err == nil || !strings.Contains(err.Error(), "db unavailable") {
		t.Fatalf("err = %v, want the authorization lookup failure", err)
	}
	if len(h.invoker.gotRequests) != 0 {
		t.Error("routed to a provider although the authorization check failed")
	}
}

// ─── ambiguity is still refused ──────────────────────────────────────────────

func TestMultipleTenantDefaultsRemainAmbiguous(t *testing.T) {
	h := newRoutingHarness(t, []connector.Connector{
		payConn("conn-1", "stripe", ""),
		payConn("conn-2", "adyen", zeroBrand),
		payConn("conn-b", "adyen", brandB),
	})
	canonical := h.assertAmbiguous(t, brandCtx(testTenant, brandNew))
	if !strings.Contains(canonical.Message, brandNew) {
		t.Errorf("message %q should name the brand that could not be routed", canonical.Message)
	}
	h.assertAmbiguous(t, brandCtx(testTenant, ""))
}

func TestDuplicateBrandMatchesAreAmbiguousEvenWithADefault(t *testing.T) {
	h := newRoutingHarness(t, []connector.Connector{
		payConn("conn-b1", "stripe", brandB),
		payConn("conn-b2", "adyen", brandB),
		payConn("conn-default", "stripe", ""),
	})
	// Two matches at the deciding step stop there; the default is not a
	// tie-breaker for a misconfigured brand.
	h.assertAmbiguous(t, brandCtx(testTenant, brandB))
}

func TestTwoAuthorizedConnectorsAreAmbiguous(t *testing.T) {
	auths := &fakeBrandAuths{grants: map[string]map[string]grant{
		"conn-a": {brandSub: {active: true}},
		"conn-b": {brandSub: {active: true}},
	}}
	h := newRoutingHarness(t, []connector.Connector{
		payConn("conn-a", "stripe", brandA),
		payConn("conn-b", "adyen", brandB),
		payConn("conn-default", "stripe", ""),
	}, WithBrandAuthorizations(auths))
	h.assertAmbiguous(t, brandCtx(testTenant, brandSub))
}

// ─── single-provider tenants are unchanged ───────────────────────────────────

func TestSingleConnectorIsUsedRegardlessOfBrand(t *testing.T) {
	auths := &fakeBrandAuths{}
	h := newRoutingHarness(t, []connector.Connector{payConn("conn-a", "stripe", brandA)},
		WithBrandAuthorizations(auths))

	for _, brand := range []string{brandA, brandB, "", zeroBrand} {
		if got, _ := h.authorizeAs(t, brandCtx(testTenant, brand)); got != "conn-a" {
			t.Errorf("brand %q reached %s, want the only connector", brand, got)
		}
	}
	if auths.calls != 0 {
		t.Errorf("a single candidate consulted brand authorizations %d times", auths.calls)
	}
	if !strings.Contains(h.logs.String(), "selection_method="+selectedSingle) {
		t.Error("single-candidate selection is not on the audit log")
	}
}

// ─── tenant isolation ────────────────────────────────────────────────────────

func TestBrandRoutingNeverCrossesTenants(t *testing.T) {
	withTenant := func(c connector.Connector, tenant string) connector.Connector {
		c.TenantID = tenant
		return c
	}
	// Both tenants use brand A, and tenant A authorised brandSub on its connector.
	auths := &fakeBrandAuths{grants: map[string]map[string]grant{
		"conn-a1": {brandSub: {active: true}},
	}}
	h := newRoutingHarness(t, []connector.Connector{
		withTenant(payConn("conn-a1", "stripe", brandA), tenantA),
		withTenant(payConn("conn-a2", "adyen", ""), tenantA),
		withTenant(payConn("conn-b1", "adyen", brandA), tenantB),
		withTenant(payConn("conn-b2", "stripe", ""), tenantB),
	}, WithBrandAuthorizations(auths))

	if got, _ := h.authorizeAs(t, brandCtx(tenantA, brandA)); got != "conn-a1" {
		t.Errorf("tenant A brand A reached %s", got)
	}
	if got, _ := h.authorizeAs(t, brandCtx(tenantB, brandA)); got != "conn-b1" {
		t.Errorf("tenant B brand A reached %s — a cross-tenant connector", got)
	}
	if got, _ := h.authorizeAs(t, brandCtx(tenantA, brandSub)); got != "conn-a1" {
		t.Errorf("tenant A sub-brand reached %s", got)
	}
	// Tenant A's authorization must not pull tenant B's sub-brand onto it.
	if got, _ := h.authorizeAs(t, brandCtx(tenantB, brandSub)); got != "conn-b2" {
		t.Errorf("tenant B sub-brand reached %s, want its own default", got)
	}
}

// ─── ACTIVE + UAT stays protected ────────────────────────────────────────────

func TestActiveAndUATForTheSameBrandAreAmbiguous(t *testing.T) {
	active := nexusConnector("conn-a", tenantA, connector.StatusActive, "")
	active.BrandID = brandA
	uat := nexusConnector("conn-uat", tenantA, connector.StatusSandbox, guardrail.UATProductionTestSubscribers)
	uat.BrandID = brandA
	h := newProvHarness(t, []connector.Connector{active, uat}, nil,
		interpreted(subscriberBody, "SUCCESS", "100", ""), nil)

	_, err := h.gw.GetSubscriber(brandCtx(tenantA, brandA), subscriberReq())
	assertCode(t, err, pc.ErrCodeUnsupported)
	if len(h.invoker.gotRequests) != 0 {
		t.Error("an ACTIVE and a UAT connection for one brand were resolved by guessing")
	}
}

func TestActiveAndUATOnDifferentBrandsEachRouteToTheirOwn(t *testing.T) {
	active := nexusConnector("conn-a", tenantA, connector.StatusActive, "")
	active.BrandID = brandA
	uat := nexusConnector("conn-uat", tenantA, connector.StatusSandbox, guardrail.UATProductionTestSubscribers)
	uat.BrandID = brandB
	rows := []connector.Connector{active, uat}

	h := newProvHarness(t, rows, nil, interpreted(subscriberBody, "SUCCESS", "100", ""), nil)
	if _, err := h.gw.GetSubscriber(brandCtx(tenantA, brandA), subscriberReq()); err != nil {
		t.Fatalf("brand A read: %v", err)
	}
	if _, err := h.gw.GetSubscriber(brandCtx(tenantA, brandB), subscriberReq()); err != nil {
		t.Fatalf("brand B read: %v", err)
	}
	if h.invoker.gotRequests[0].ConnectorID != "conn-a" || h.invoker.gotRequests[1].ConnectorID != "conn-uat" {
		t.Errorf("reads reached %s and %s", h.invoker.gotRequests[0].ConnectorID, h.invoker.gotRequests[1].ConnectorID)
	}
	if h.bound[0] != "conn-a" || h.bound[1] != "conn-uat" {
		t.Errorf("adapter bound to %v, want each brand's own connector", h.bound)
	}

	// The UAT device-lookup refusal still applies when routing chose the UAT
	// connection out of several.
	h = newProvHarness(t, rows, nil, interpreted(subscriberBody, "SUCCESS", "100", ""), nil)
	_, err := h.gw.GetDevice(brandCtx(tenantA, brandB), &pc.DeviceGetRequest{IMEI: "356938035643809"})
	assertCode(t, err, pc.ErrCodeUnsupported)
	if len(h.invoker.gotRequests) != 0 {
		t.Error("a UAT device lookup was dispatched after brand routing")
	}
}

// ─── errors after routing ────────────────────────────────────────────────────

func TestRoutedProviderWithNoAdapterIsUnsupported(t *testing.T) {
	h := newRoutingHarness(t, []connector.Connector{
		payConn("conn-a", "stripe", brandA),
		payConn("conn-b", "some-acquirer-we-have-not-built", brandB),
	})
	_, err := h.gw.Authorize(brandCtx(testTenant, brandB), authorizeRequest())
	canonical := assertCode(t, err, pc.ErrCodeUnsupported)
	if !strings.Contains(canonical.Message, "no adapter") {
		t.Errorf("message %q should say no adapter implements it", canonical.Message)
	}
	if len(h.invoker.gotRequests) != 0 {
		t.Error("sent a canonical payload to a provider with no adapter")
	}
}

// ─── audit log ───────────────────────────────────────────────────────────────

func TestRoutingDecisionIsLoggedWithoutCredentials(t *testing.T) {
	h := newRoutingHarness(t, []connector.Connector{
		payConn("conn-a", "stripe", brandA),
		payConn("conn-b", "adyen", brandB),
	})
	h.authorizeAs(t, brandCtx(testTenant, brandB))

	logs := h.logs.String()
	for _, want := range []string{
		"selection_method=" + selectedBrandMatch,
		"connector_id=conn-b",
		"provider=adyen",
		"brand_id=" + brandB,
		"tenant_id=" + testTenant,
	} {
		if !strings.Contains(logs, want) {
			t.Errorf("audit log missing %q:\n%s", want, logs)
		}
	}
	if strings.Contains(logs, "zoikonex/tenants/") {
		t.Error("audit log contains a vault credential path")
	}
}
