package providergateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/url"
	"strings"
	"testing"

	stripeadapter "zoikonex/integration-ecosystem/internal/adapter/stripe"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/domain/invocation"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
	invocationUC "zoikonex/integration-ecosystem/internal/usecase/invocation"
)

// Tests for the canonical provider gateway — ED-2026-08 §6 / D-4.
//
// The properties under test are the ones that make the abstraction real rather
// than nominal:
//
//   - A caller names an OPERATION, never a connector or a provider, and the
//     gateway resolves the connection from the tenant's own configuration.
//   - Two active providers for one capability is refused, not silently resolved
//     by list order (§6.2).
//   - Every call goes through the invocation layer, so the credential resolution,
//     certification gate, rate limit and ledger still apply. An adapter cannot
//     make its own request.
//   - The money-preservation check is enforced by this layer, not trusted to the
//     adapter (§6.1).

// ─── fakes ────────────────────────────────────────────────────────────────────

type fakeConnectors struct {
	rows []connector.Connector
	err  error
	// lastQuery records what the gateway asked for, so a test can prove the
	// resolution was tenant-scoped and status-filtered rather than a blind list.
	lastTenant, lastType, lastStatus string
}

func (f *fakeConnectors) ListByTenant(_ context.Context, tenantID, connectorType, status string) ([]connector.Connector, error) {
	f.lastTenant, f.lastType, f.lastStatus = tenantID, connectorType, status
	if f.err != nil {
		return nil, f.err
	}
	out := make([]connector.Connector, 0, len(f.rows))
	for _, c := range f.rows {
		// A row that sets Status or TenantID is filtered on it, as the real
		// repository filters; rows that leave them empty match any query, which is
		// what the payment tests were written against.
		if c.ConnectorType != connectorType {
			continue
		}
		if c.Status != "" && c.Status != status {
			continue
		}
		if c.TenantID != "" && c.TenantID != tenantID {
			continue
		}
		out = append(out, c)
	}
	return out, nil
}

func (f *fakeConnectors) Create(context.Context, *connector.Connector) error { return nil }
func (f *fakeConnectors) Update(context.Context, *connector.Connector) error { return nil }
func (f *fakeConnectors) GetByID(context.Context, string) (*connector.Connector, error) {
	return nil, errors.New("not used")
}

type fakeInvoker struct {
	// gotRequests captures every call the gateway made, which is how the tests
	// assert that an adapter's output reached the controlled path.
	gotRequests []invocationUC.Request
	result      *invocationUC.Result
	err         error
}

func (f *fakeInvoker) Invoke(_ context.Context, req invocationUC.Request) (*invocationUC.Result, error) {
	f.gotRequests = append(f.gotRequests, req)
	return f.result, f.err
}

func (f *fakeInvoker) ListInvocations(context.Context, string, int) ([]invocation.Record, error) {
	return nil, nil
}

// ─── harness ──────────────────────────────────────────────────────────────────

const testTenant = "11111111-1111-1111-1111-111111111111"

func stripeConnector(id string) connector.Connector {
	return connector.Connector{
		ConnectorID:   id,
		ConnectorName: "gomobile-stripe-live",
		ConnectorType: "PAYMENT_GATEWAY",
		ProviderName:  "stripe",
	}
}

func newHarness(t *testing.T, rows []connector.Connector, res *invocationUC.Result, invokeErr error) (Usecase, *fakeConnectors, *fakeInvoker) {
	t.Helper()
	conns := &fakeConnectors{rows: rows}
	invoker := &fakeInvoker{result: res, err: invokeErr}

	registry := pc.NewRegistry()
	if err := registry.Register(stripeadapter.New()); err != nil {
		t.Fatalf("register stripe adapter: %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return NewUsecase(conns, registry, invoker, logger), conns, invoker
}

func tenantCtx() context.Context {
	// The tenant comes from the verified JWT in production; here it is seeded onto
	// the context the same way the middleware does.
	return context.WithValue(context.Background(), postgres.TenantIDKey, testTenant)
}

func authorizeRequest() *pc.PaymentAuthorizeRequest {
	return &pc.PaymentAuthorizeRequest{
		IdempotencyKey:     "idem_gw_0001",
		Amount:             pc.Money{AmountMinorUnits: 4999, CurrencyCode: "GBP"},
		PaymentMethodToken: "pm_1PfakeCardVisa",
		Capture:            false,
		Reference:          "ord_7c1f",
	}
}

func providerOK(body string) *invocationUC.Result {
	return &invocationUC.Result{
		InvocationID: "inv_0001",
		Status:       200,
		Body:         []byte(body),
		Attempts:     1,
		DurationMs:   142,
		Outcome:      "SUCCESS",
		Provider:     "stripe",
	}
}

const requiresCaptureBody = `{"id":"pi_3PfakeAuthOnly0001","object":"payment_intent",` +
	`"amount":4999,"currency":"gbp","status":"requires_capture","created":1723507200}`

// ─── the caller never names a provider ────────────────────────────────────────

func TestAuthorizeResolvesTheConnectorFromTheTenantsOwnConfiguration(t *testing.T) {
	gw, conns, invoker := newHarness(t,
		[]connector.Connector{stripeConnector("conn-a")},
		providerOK(requiresCaptureBody), nil)

	result, err := gw.Authorize(tenantCtx(), authorizeRequest())
	if err != nil {
		t.Fatalf("Authorize: %v", err)
	}

	// The request named no connector, so the lookup must have been derived: the
	// caller's tenant, the capability the operation belongs to, ACTIVE only.
	if conns.lastTenant != testTenant {
		t.Errorf("resolved with tenant %q, want %q — a cross-tenant lookup would be a tenancy breach",
			conns.lastTenant, testTenant)
	}
	if conns.lastType != string(pc.CapabilityPayment) {
		t.Errorf("resolved capability %q, want %q", conns.lastType, pc.CapabilityPayment)
	}
	if conns.lastStatus != connector.StatusActive {
		t.Errorf("resolved status %q, want %q — a suspended connection must not serve traffic",
			conns.lastStatus, connector.StatusActive)
	}

	resp, ok := result.Response.(*pc.PaymentAuthorizeResponse)
	if !ok {
		t.Fatalf("Response is %T, want *providercontract.PaymentAuthorizeResponse", result.Response)
	}
	if resp.Status != pc.PaymentAuthorized {
		t.Errorf("status = %q, want AUTHORIZED", resp.Status)
	}
	if result.ContractVersion != pc.ContractVersion {
		t.Errorf("contract_version = %q, want %q", result.ContractVersion, pc.ContractVersion)
	}
	if result.ProviderAPIVersion == "" {
		t.Error("provider_api_version is empty; §6.1 requires the pinned version be reported")
	}
	if result.InvocationID != "inv_0001" {
		t.Errorf("invocation_id = %q; the canonical result must link to the ledger row", result.InvocationID)
	}
	if len(invoker.gotRequests) != 1 {
		t.Fatalf("made %d provider calls, want exactly 1", len(invoker.gotRequests))
	}
}

// Every call must travel the invocation path, because that is where the
// credential, the certification gate, the rate limit and the ledger live. This
// test asserts the adapter's translated output actually arrived there.
func TestTheAdaptersTranslatedCallGoesThroughTheControlledInvocationPath(t *testing.T) {
	gw, _, invoker := newHarness(t,
		[]connector.Connector{stripeConnector("conn-a")},
		providerOK(requiresCaptureBody), nil)

	if _, err := gw.Authorize(tenantCtx(), authorizeRequest()); err != nil {
		t.Fatalf("Authorize: %v", err)
	}
	got := invoker.gotRequests[0]

	if got.ConnectorID != "conn-a" {
		t.Errorf("invoked connector %q, want the resolved conn-a", got.ConnectorID)
	}
	if got.Operation != "payment_intent_create" {
		t.Errorf("operation = %q; it must be the capability-matrix entry that authorises the call", got.Operation)
	}
	if got.ContentType != "application/x-www-form-urlencoded" {
		t.Errorf("content type = %q, want the adapter's form encoding — the gateway must not force JSON", got.ContentType)
	}
	if got.IdempotencyKey != "idem_gw_0001" {
		t.Errorf("idempotency key = %q; a payment authorization must be replay-detectable end to end", got.IdempotencyKey)
	}
	form, err := url.ParseQuery(string(got.Body))
	if err != nil {
		t.Fatalf("body reaching the invocation layer is not valid form encoding: %v", err)
	}
	if form.Get("amount") != "4999" || form.Get("currency") != "gbp" {
		t.Errorf("provider-shaped body lost the amount: %v", form)
	}
}

// The canonical response must not carry the provider's shapes northbound, even
// though it does report which provider served the call for support purposes.
func TestCanonicalResultCarriesProvenanceWithoutProviderShapes(t *testing.T) {
	gw, _, _ := newHarness(t,
		[]connector.Connector{stripeConnector("conn-a")},
		providerOK(requiresCaptureBody), nil)

	result, err := gw.Authorize(tenantCtx(), authorizeRequest())
	if err != nil {
		t.Fatalf("Authorize: %v", err)
	}
	if result.Provider != "stripe" {
		t.Errorf("provider = %q, want stripe as diagnostic provenance", result.Provider)
	}

	body, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	got := strings.ToLower(string(body))
	for _, forbidden := range []string{"payment_intent", "capture_method", "client_secret", "livemode"} {
		if strings.Contains(got, forbidden) {
			t.Errorf("result leaks Stripe field name %q: %s", forbidden, body)
		}
	}
}

// ─── §6.2: refuse to guess which provider serves a capability ─────────────────

func TestTwoActiveProvidersForOneCapabilityIsRefusedNotGuessed(t *testing.T) {
	second := stripeConnector("conn-b")
	second.ProviderName = "adyen"
	second.ConnectorName = "gomobile-adyen-live"

	gw, _, invoker := newHarness(t,
		[]connector.Connector{stripeConnector("conn-a"), second},
		providerOK(requiresCaptureBody), nil)

	_, err := gw.Authorize(tenantCtx(), authorizeRequest())
	canonical := assertCode(t, err, pc.ErrCodeUnsupported)
	if !strings.Contains(canonical.Message, "routing") {
		t.Errorf("message %q should say routing is unimplemented, so an operator knows what to do", canonical.Message)
	}
	if len(invoker.gotRequests) != 0 {
		t.Errorf("made %d provider calls while the provider was ambiguous; it must make none", len(invoker.gotRequests))
	}
}

func TestNoActiveConnectorIsAClearRefusal(t *testing.T) {
	gw, _, invoker := newHarness(t, nil, providerOK(requiresCaptureBody), nil)

	_, err := gw.Authorize(tenantCtx(), authorizeRequest())
	canonical := assertCode(t, err, pc.ErrCodeUnsupported)
	if canonical.Retryable {
		t.Error("an unconfigured capability is not fixed by retrying")
	}
	if len(invoker.gotRequests) != 0 {
		t.Error("attempted a provider call with no connection configured")
	}
}

// A provider registered with no adapter must fail as unsupported, not be
// passed through with a canonical payload the provider cannot read.
func TestProviderWithNoRegisteredAdapterIsUnsupported(t *testing.T) {
	orphan := stripeConnector("conn-a")
	orphan.ProviderName = "some-acquirer-we-have-not-built"

	gw, _, invoker := newHarness(t, []connector.Connector{orphan}, providerOK(requiresCaptureBody), nil)

	_, err := gw.Authorize(tenantCtx(), authorizeRequest())
	assertCode(t, err, pc.ErrCodeUnsupported)
	if len(invoker.gotRequests) != 0 {
		t.Error("sent a canonical payload to a provider with no adapter")
	}
}

// ─── validation happens before anything is spent ──────────────────────────────

func TestInvalidCanonicalRequestNeverReachesAProvider(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*pc.PaymentAuthorizeRequest)
	}{
		{"no idempotency key", func(r *pc.PaymentAuthorizeRequest) { r.IdempotencyKey = "" }},
		{"no payment method token", func(r *pc.PaymentAuthorizeRequest) { r.PaymentMethodToken = "" }},
		{"negative amount", func(r *pc.PaymentAuthorizeRequest) { r.Amount.AmountMinorUnits = -100 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gw, conns, invoker := newHarness(t,
				[]connector.Connector{stripeConnector("conn-a")},
				providerOK(requiresCaptureBody), nil)

			req := authorizeRequest()
			tc.mutate(req)

			_, err := gw.Authorize(tenantCtx(), req)
			assertCode(t, err, pc.ErrCodeInvalidRequest)
			if len(invoker.gotRequests) != 0 {
				t.Error("a malformed request reached the provider")
			}
			if conns.lastTenant != "" {
				t.Error("a malformed request triggered a connector lookup; validation must come first")
			}
		})
	}
}

// ─── §6.1 money preservation is verified here, not trusted ────────────────────

// If a provider (or an adapter defect) returns a different amount than the one
// authorized, the gateway must refuse the result rather than report a payment for
// the wrong sum.
func TestAResponseWithADifferentAmountIsRejected(t *testing.T) {
	const wrongAmount = `{"id":"pi_wrong","object":"payment_intent",` +
		`"amount":9999,"currency":"gbp","status":"requires_capture","created":1723507200}`

	gw, _, _ := newHarness(t,
		[]connector.Connector{stripeConnector("conn-a")},
		providerOK(wrongAmount), nil)

	result, err := gw.Authorize(tenantCtx(), authorizeRequest())
	if result != nil {
		t.Errorf("returned a result %+v for an authorization whose amount changed", result)
	}
	canonical := assertCode(t, err, pc.ErrCodeUnmapped)
	if !strings.Contains(canonical.Message, "4999") || !strings.Contains(canonical.Message, "9999") {
		t.Errorf("message %q should name both amounts so the discrepancy is diagnosable", canonical.Message)
	}
}

func TestACurrencyChangeIsRejected(t *testing.T) {
	const wrongCurrency = `{"id":"pi_wrong_ccy","object":"payment_intent",` +
		`"amount":4999,"currency":"usd","status":"requires_capture","created":1723507200}`

	gw, _, _ := newHarness(t,
		[]connector.Connector{stripeConnector("conn-a")},
		providerOK(wrongCurrency), nil)

	_, err := gw.Authorize(tenantCtx(), authorizeRequest())
	assertCode(t, err, pc.ErrCodeUnmapped)
}

// ─── provider outcomes vs gateway faults ──────────────────────────────────────

// A card decline arrives as HTTP 402 with a body. It is a business outcome and
// must be translated, not treated as a transport failure.
func TestADeclineIsTranslatedRatherThanTreatedAsAFault(t *testing.T) {
	declineBody := `{"error":{"type":"card_error","code":"card_declined",` +
		`"decline_code":"insufficient_funds","message":"Your card has insufficient funds."}}`

	res := providerOK(declineBody)
	res.Status = 402
	res.Outcome = "PROVIDER_ERROR"

	// The invocation layer reports a non-2xx as an error while still returning the
	// body, which is exactly the case the gateway must not mis-handle.
	gw, _, _ := newHarness(t, []connector.Connector{stripeConnector("conn-a")}, res, errors.New("provider returned 402"))

	_, err := gw.Authorize(tenantCtx(), authorizeRequest())
	canonical := assertCode(t, err, pc.ErrCodeDeclined)
	if canonical.Retryable {
		t.Fatal("a decline was marked retryable; retrying a refused card is a compliance problem")
	}
	if strings.Contains(strings.ToLower(canonical.Message), "your card") {
		t.Errorf("message %q is the provider's own wording", canonical.Message)
	}
}

// A refusal before the provider was reached is not a provider outcome, and the
// canonical error must say which control refused.
func TestAGatewayRefusalIsNotReportedAsAProviderOutcome(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		wantCode pc.ErrorCode
	}{
		{"local rate limit", invocationUC.ErrRateLimited, pc.ErrCodeRateLimited},
		{"connector inactive", invocationUC.ErrConnectorInactive, pc.ErrCodeUnsupported},
		{"operation not in the capability matrix", invocationUC.ErrOperationNotFound, pc.ErrCodeUnsupported},
		{"auth method unsupported", invocationUC.ErrUnsupportedAuth, pc.ErrCodeUnsupported},
		{"breaker or bulkhead", invocationUC.ErrProviderSuspended, pc.ErrCodeProviderUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// No body: the provider was never reached.
			res := &invocationUC.Result{InvocationID: "inv_x", Attempts: 0, Outcome: "REFUSED"}
			gw, _, _ := newHarness(t, []connector.Connector{stripeConnector("conn-a")}, res, tc.err)

			_, err := gw.Authorize(tenantCtx(), authorizeRequest())
			assertCode(t, err, tc.wantCode)
		})
	}
}

// If the invocation layer returns nothing at all, the gateway must not translate
// an absent response — a nil result dereferenced here would be a 500.
func TestANilInvocationResultIsHandledRatherThanDereferenced(t *testing.T) {
	conns := &fakeConnectors{rows: []connector.Connector{stripeConnector("conn-a")}}
	invoker := &fakeInvoker{result: nil, err: errors.New("gateway exploded")}
	registry := pc.NewRegistry()
	if err := registry.Register(stripeadapter.New()); err != nil {
		t.Fatalf("register: %v", err)
	}
	gw := NewUsecase(conns, registry, invoker, slog.New(slog.NewTextHandler(io.Discard, nil)))

	_, err := gw.Authorize(tenantCtx(), authorizeRequest())
	canonical := assertCode(t, err, pc.ErrCodeProviderUnavailable)
	if !strings.Contains(canonical.Message, "not attempted") {
		t.Errorf("message %q should make clear the call never happened, which decides whether a retry is safe",
			canonical.Message)
	}
}

// ─── tax capability ───────────────────────────────────────────────────────────

// No tax adapter is registered yet. That must present as UNSUPPORTED_OPERATION
// rather than a passthrough of a canonical payload no tax provider understands.
func TestTaxWithoutARegisteredAdapterIsUnsupported(t *testing.T) {
	taxConn := connector.Connector{
		ConnectorID:   "conn-tax",
		ConnectorName: "gomobile-suretax",
		ConnectorType: "TAX_PROVIDER",
		ProviderName:  "suretax",
	}
	gw, _, invoker := newHarness(t, []connector.Connector{taxConn}, providerOK(`{}`), nil)

	_, err := gw.CalculateTax(tenantCtx(), &pc.TaxCalculateRequest{
		Jurisdiction:    "US-CA",
		TransactionType: "MOBILE_VOICE",
		LineItems: []pc.TaxLineItem{
			{SKU: "plan_unlimited", Amount: pc.Money{AmountMinorUnits: 3500, CurrencyCode: "USD"}},
		},
	})
	assertCode(t, err, pc.ErrCodeUnsupported)
	if len(invoker.gotRequests) != 0 {
		t.Error("called a tax provider with no adapter to translate the request")
	}
}

func TestTaxRequestIsValidatedBeforeResolution(t *testing.T) {
	gw, conns, _ := newHarness(t, nil, providerOK(`{}`), nil)

	_, err := gw.CalculateTax(tenantCtx(), &pc.TaxCalculateRequest{Jurisdiction: "", LineItems: nil})
	assertCode(t, err, pc.ErrCodeInvalidRequest)
	if conns.lastTenant != "" {
		t.Error("an invalid tax request triggered a connector lookup")
	}
}

// ─── helpers ─────────────────────────────────────────────────────────────────

func assertCode(t *testing.T, err error, want pc.ErrorCode) *pc.Error {
	t.Helper()
	if err == nil {
		t.Fatalf("expected a %s error, got nil", want)
	}
	var canonical *pc.Error
	if !errors.As(err, &canonical) {
		t.Fatalf("error is %T (%v), not *providercontract.Error", err, err)
	}
	if canonical.Code != want {
		t.Fatalf("code = %q, want %q (error: %v)", canonical.Code, want, err)
	}
	return canonical
}
