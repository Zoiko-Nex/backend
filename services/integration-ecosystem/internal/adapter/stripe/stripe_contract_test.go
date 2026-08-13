package stripe

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// Contract tests for the Stripe anti-corruption layer — ED-2026-08 §6.1, which
// requires "contract tests against version-controlled fixtures".
//
// These tests exist to defend four properties that are easy to break silently:
//
//  1. Representation may change across the boundary; the economic amount may not
//     (§4.5, §6.1). Proven with AssertPreserved, not by eyeballing the mapping.
//  2. Every provider error lands on a canonical code, and retryability is derived
//     from that code — so a caller never switches on a Stripe string.
//  3. No Stripe-shaped type escapes northbound (§6). Enforced structurally below,
//     not by convention.
//  4. An unrecognised provider response is a visible defect, never a success.

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return b
}

func canonicalRequest() *pc.PaymentAuthorizeRequest {
	return &pc.PaymentAuthorizeRequest{
		IdempotencyKey:     "idem_2026_08_13_0001",
		Amount:             pc.Money{AmountMinorUnits: 4999, CurrencyCode: "GBP", RoundingPolicyID: "rp_half_up_2"},
		PaymentMethodToken: "pm_1PfakeCardVisa",
		Capture:            false,
		Reference:          "ord_7c1f",
		CustomerRef:        "cust_9931",
		Description:        "DriverZ monthly plan",
	}
}

// ─── Build: canonical JSON → Stripe form encoding ─────────────────────────────

func TestBuildEncodesCanonicalRequestAsStripeForm(t *testing.T) {
	a := New()
	call, err := a.Build(context.Background(), pc.OpPaymentAuthorize, canonicalRequest())
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	if call.ContentType != "application/x-www-form-urlencoded" {
		t.Errorf("content type = %q, want form encoding (Stripe does not accept JSON here)", call.ContentType)
	}
	if call.OperationName != opAuthorize {
		t.Errorf("operation name = %q, want %q — must match the capability-matrix entry that authorises the call",
			call.OperationName, opAuthorize)
	}
	if call.IdempotencyKey != "idem_2026_08_13_0001" {
		t.Errorf("idempotency key not carried through: %q", call.IdempotencyKey)
	}
	if got := call.Headers["Stripe-Version"]; got != apiVersion {
		t.Errorf("Stripe-Version = %q, want the pinned %q (§6.1 requires pinning)", got, apiVersion)
	}

	form, err := url.ParseQuery(string(call.Body))
	if err != nil {
		t.Fatalf("body is not valid form encoding: %v", err)
	}
	want := map[string]string{
		"amount":                             "4999",
		"currency":                           "gbp",
		"payment_method":                     "pm_1PfakeCardVisa",
		"confirm":                            "true",
		"capture_method":                     "manual",
		"automatic_payment_methods[enabled]": "true",
		"automatic_payment_methods[allow_redirects]": "never",
		"description":                     "DriverZ monthly plan",
		"metadata[zoikonex_reference]":    "ord_7c1f",
		"metadata[zoikonex_customer_ref]": "cust_9931",
	}
	for k, v := range want {
		if got := form.Get(k); got != v {
			t.Errorf("form[%s] = %q, want %q", k, got, v)
		}
	}
}

// The amount must reach the provider as an integer count of minor units. A
// decimal or float here would be a money-standard violation (CLAUDE.md §16) and
// would silently change what the customer is charged in a 0- or 3-exponent
// currency.
func TestBuildSendsIntegerMinorUnitsForNonTwoExponentCurrency(t *testing.T) {
	cases := []struct {
		name     string
		minor    int64
		currency string
		want     string
	}{
		{"JPY has no minor unit", 120000, "JPY", "120000"},
		{"KWD has three", 1234567, "KWD", "1234567"},
		{"GBP has two", 4999, "GBP", "4999"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := canonicalRequest()
			req.Amount = pc.Money{AmountMinorUnits: tc.minor, CurrencyCode: tc.currency}

			call, err := New().Build(context.Background(), pc.OpPaymentAuthorize, req)
			if err != nil {
				t.Fatalf("Build: %v", err)
			}
			form, _ := url.ParseQuery(string(call.Body))
			if got := form.Get("amount"); got != tc.want {
				t.Errorf("amount = %q, want %q", got, tc.want)
			}
			if strings.ContainsAny(form.Get("amount"), ".,") {
				t.Errorf("amount %q contains a decimal separator: the money standard forbids a fractional representation", form.Get("amount"))
			}
		})
	}
}

func TestBuildCaptureFlagMapsToStripeCaptureMethod(t *testing.T) {
	for _, tc := range []struct {
		capture bool
		want    string
	}{
		{true, "automatic"},
		{false, "manual"},
	} {
		req := canonicalRequest()
		req.Capture = tc.capture
		call, err := New().Build(context.Background(), pc.OpPaymentAuthorize, req)
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		form, _ := url.ParseQuery(string(call.Body))
		if got := form.Get("capture_method"); got != tc.want {
			t.Errorf("capture=%v gave capture_method=%q, want %q", tc.capture, got, tc.want)
		}
	}
}

// A caller's metadata key must not be able to break out of Stripe's bracketed
// nested-key encoding and inject a sibling parameter.
func TestBuildSanitizesMetadataKeysAgainstFormInjection(t *testing.T) {
	req := canonicalRequest()
	req.Metadata = map[string]string{"evil]&amount": "1"}

	call, err := New().Build(context.Background(), pc.OpPaymentAuthorize, req)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	form, err := url.ParseQuery(string(call.Body))
	if err != nil {
		t.Fatalf("body is not valid form encoding: %v", err)
	}
	if got := form.Get("amount"); got != "4999" {
		t.Fatalf("metadata key injection changed the amount to %q — the sanitizer failed", got)
	}
	if _, present := form["metadata[evil]"]; present {
		t.Errorf("bracket survived sanitization: %v", form)
	}
	if form.Get("metadata[evil__amount]") != "1" {
		t.Errorf("sanitized key missing, form was: %v", form)
	}
}

func TestBuildRejectsRequestsThatViolateTheContract(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*pc.PaymentAuthorizeRequest)
	}{
		{"no idempotency key", func(r *pc.PaymentAuthorizeRequest) { r.IdempotencyKey = " " }},
		{"no payment method token", func(r *pc.PaymentAuthorizeRequest) { r.PaymentMethodToken = "" }},
		{"lowercase currency", func(r *pc.PaymentAuthorizeRequest) { r.Amount.CurrencyCode = "gbp" }},
		{"negative amount", func(r *pc.PaymentAuthorizeRequest) { r.Amount.AmountMinorUnits = -1 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := canonicalRequest()
			tc.mutate(req)
			_, err := New().Build(context.Background(), pc.OpPaymentAuthorize, req)
			assertCanonicalCode(t, err, pc.ErrCodeInvalidRequest)
		})
	}
}

func TestBuildRefusesOperationsThisAdapterDoesNotImplement(t *testing.T) {
	_, err := New().Build(context.Background(), pc.OpTaxCalculate, canonicalRequest())
	assertCanonicalCode(t, err, pc.ErrCodeUnsupported)
}

// ─── Parse: Stripe fixture → canonical response ───────────────────────────────

func TestParseMapsSuccessFixturesToCanonicalStatus(t *testing.T) {
	cases := []struct {
		fixture        string
		wantStatus     pc.PaymentStatus
		wantMinor      int64
		wantCurrency   string
		wantNextURL    bool
		wantDeclineMsg string
	}{
		{fixture: "authorize_requires_capture.json", wantStatus: pc.PaymentAuthorized, wantMinor: 4999, wantCurrency: "GBP"},
		{fixture: "authorize_succeeded.json", wantStatus: pc.PaymentCaptured, wantMinor: 4999, wantCurrency: "GBP"},
		{fixture: "authorize_processing.json", wantStatus: pc.PaymentPending, wantMinor: 120000, wantCurrency: "JPY"},
		{fixture: "authorize_requires_action.json", wantStatus: pc.PaymentRequiresAction, wantMinor: 25000, wantCurrency: "EUR", wantNextURL: true},
		{
			fixture: "authorize_requires_payment_method.json", wantStatus: pc.PaymentDeclined,
			wantMinor: 7500, wantCurrency: "USD",
			wantDeclineMsg: "the payment method has expired",
		},
	}

	for _, tc := range cases {
		t.Run(tc.fixture, func(t *testing.T) {
			out, err := New().Parse(context.Background(), pc.OpPaymentAuthorize, 200, fixture(t, tc.fixture))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			resp, ok := out.(*pc.PaymentAuthorizeResponse)
			if !ok {
				t.Fatalf("Parse returned %T, want *providercontract.PaymentAuthorizeResponse", out)
			}
			if resp.Status != tc.wantStatus {
				t.Errorf("status = %q, want %q", resp.Status, tc.wantStatus)
			}
			if resp.Amount.AmountMinorUnits != tc.wantMinor {
				t.Errorf("amount = %d, want %d", resp.Amount.AmountMinorUnits, tc.wantMinor)
			}
			// Stripe lower-cases currency; the canonical contract is ISO 4217 uppercase.
			if resp.Amount.CurrencyCode != tc.wantCurrency {
				t.Errorf("currency = %q, want uppercase %q", resp.Amount.CurrencyCode, tc.wantCurrency)
			}
			if resp.ProviderReference == "" {
				t.Error("provider_reference is empty: reconciliation and refunds both need it")
			}
			if tc.wantNextURL && resp.NextActionURL == "" {
				t.Error("REQUIRES_ACTION without a next action URL leaves the caller stuck")
			}
			if tc.wantDeclineMsg != "" && resp.DeclineReason != tc.wantDeclineMsg {
				t.Errorf("decline_reason = %q, want the canonical %q", resp.DeclineReason, tc.wantDeclineMsg)
			}
			// A decline reason must never be Stripe's own string.
			if resp.DeclineReason != "" && strings.Contains(strings.ToLower(resp.DeclineReason), "your card") {
				t.Errorf("decline_reason %q is Stripe's wording leaking northbound", resp.DeclineReason)
			}
		})
	}
}

// The property §4.5 and §6.1 actually care about: the amount the caller asked for
// is the amount that comes back, through both halves of the adapter.
func TestAmountSurvivesTheRoundTripUnchanged(t *testing.T) {
	a := New()
	req := canonicalRequest()

	call, err := a.Build(context.Background(), pc.OpPaymentAuthorize, req)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	form, _ := url.ParseQuery(string(call.Body))
	if form.Get("amount") != "4999" || form.Get("currency") != "gbp" {
		t.Fatalf("provider call did not carry the canonical amount: %v", form)
	}

	out, err := a.Parse(context.Background(), pc.OpPaymentAuthorize, 200, fixture(t, "authorize_requires_capture.json"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	resp := out.(*pc.PaymentAuthorizeResponse)

	if err := pc.AssertPreserved(req.Amount, resp.Amount); err != nil {
		t.Fatalf("economic amount was altered across the boundary: %v", err)
	}
}

func TestParseNormalisesProviderTimestampToRFC3339(t *testing.T) {
	out, err := New().Parse(context.Background(), pc.OpPaymentAuthorize, 200, fixture(t, "authorize_requires_capture.json"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	got := out.(*pc.PaymentAuthorizeResponse).AuthorizedAt
	// 1723507200 == 2024-08-13T00:00:00Z. Stripe sends an epoch integer; the
	// canonical contract is RFC3339 in UTC.
	if got != "2024-08-13T00:00:00Z" {
		t.Errorf("authorized_at = %q, want %q", got, "2024-08-13T00:00:00Z")
	}
}

// An unknown provider status must surface as an adapter defect. Reporting it as
// AUTHORIZED would be the worst possible failure: a payment believed taken.
func TestParseRefusesToGuessAtAnUnknownProviderStatus(t *testing.T) {
	out, err := New().Parse(context.Background(), pc.OpPaymentAuthorize, 200, fixture(t, "authorize_unknown_status.json"))
	if out != nil {
		t.Errorf("Parse returned a response %+v alongside an unmapped status; it must return none", out)
	}
	canonical := assertCanonicalCode(t, err, pc.ErrCodeUnmapped)
	if canonical.Retryable {
		t.Error("an unmapped response must not be retryable: retrying could repeat a side effect")
	}
}

// ─── Error taxonomy ──────────────────────────────────────────────────────────

func TestParseMapsEveryErrorFixtureOntoTheCanonicalTaxonomy(t *testing.T) {
	cases := []struct {
		fixture      string
		status       int
		wantCode     pc.ErrorCode
		wantRetry    bool
		wantProvider string
	}{
		{"error_card_declined.json", 402, pc.ErrCodeDeclined, false, "generic_decline"},
		{"error_insufficient_funds.json", 402, pc.ErrCodeDeclined, false, "insufficient_funds"},
		{"error_authentication.json", 401, pc.ErrCodeAuthentication, false, "api_key_expired"},
		{"error_rate_limited.json", 429, pc.ErrCodeRateLimited, true, "rate_limit"},
		{"error_api_error.json", 500, pc.ErrCodeProviderUnavailable, true, ""},
		{"error_idempotency_reuse.json", 400, pc.ErrCodeDuplicate, false, "idempotency_key_in_use"},
		{"error_invalid_request.json", 400, pc.ErrCodeInvalidRequest, false, "parameter_invalid_integer"},
	}

	for _, tc := range cases {
		t.Run(tc.fixture, func(t *testing.T) {
			out, err := New().Parse(context.Background(), pc.OpPaymentAuthorize, tc.status, fixture(t, tc.fixture))
			if out != nil {
				t.Errorf("Parse returned %+v on an error response", out)
			}
			canonical := assertCanonicalCode(t, err, tc.wantCode)
			if canonical.Retryable != tc.wantRetry {
				t.Errorf("retryable = %v, want %v (derived from the code, not chosen per call)",
					canonical.Retryable, tc.wantRetry)
			}
			if tc.wantProvider != "" && canonical.ProviderCode != tc.wantProvider {
				t.Errorf("provider_code = %q, want %q — diagnostic only, but it must be accurate",
					canonical.ProviderCode, tc.wantProvider)
			}
			if canonical.Message == "" {
				t.Error("canonical message is empty; support has nothing to read")
			}
		})
	}
}

// A decline is a business outcome, and the one thing that must never happen is a
// retry loop against a card the issuer already refused.
func TestDeclineIsNeverRetryable(t *testing.T) {
	for _, f := range []string{"error_card_declined.json", "error_insufficient_funds.json"} {
		_, err := New().Parse(context.Background(), pc.OpPaymentAuthorize, 402, fixture(t, f))
		canonical := assertCanonicalCode(t, err, pc.ErrCodeDeclined)
		if canonical.Retryable {
			t.Fatalf("%s produced a retryable decline: a retry storm against a refused card is a compliance problem", f)
		}
	}
}

// When something other than Stripe answers — an edge proxy, a captive portal —
// the body is unusable. The adapter must classify from the HTTP status rather
// than inventing a class, and must not crash on non-JSON.
func TestParseHandlesANonStripeBodyWithoutGuessing(t *testing.T) {
	body := fixture(t, "error_html_gateway.html")

	out, err := New().Parse(context.Background(), pc.OpPaymentAuthorize, 503, body)
	if out != nil {
		t.Errorf("Parse returned %+v for an HTML error page", out)
	}
	canonical := assertCanonicalCode(t, err, pc.ErrCodeProviderUnavailable)
	if !canonical.Retryable {
		t.Error("a 503 from an intermediary is exactly the case retries exist for")
	}

	// A 2xx carrying HTML is worse: it must not be read as a successful payment.
	out, err = New().Parse(context.Background(), pc.OpPaymentAuthorize, 200, body)
	if out != nil {
		t.Errorf("an HTML body on HTTP 200 produced a response %+v", out)
	}
	assertCanonicalCode(t, err, pc.ErrCodeUnmapped)
}

// Provider diagnostics are carried for support but bounded, so an adapter cannot
// be used to blow up a log line or an error envelope.
func TestProviderDiagnosticsAreBounded(t *testing.T) {
	huge := strings.Repeat("A", 10_000)
	_, err := New().Parse(context.Background(), pc.OpPaymentAuthorize, 500, []byte(huge))
	canonical := assertCanonicalCode(t, err, pc.ErrCodeProviderUnavailable)
	if len(canonical.ProviderMessage) > 200 {
		t.Errorf("provider_message is %d bytes; it must be truncated", len(canonical.ProviderMessage))
	}
}

// ─── §6: no supplier-specific model northbound ───────────────────────────────

// This is the structural enforcement of the rule the whole package exists for.
// Walking the returned type proves no Stripe-declared type is reachable from a
// canonical response — a guarantee a code review can miss but a test cannot.
func TestNoStripeTypeIsReachableFromACanonicalResponse(t *testing.T) {
	out, err := New().Parse(context.Background(), pc.OpPaymentAuthorize, 200, fixture(t, "authorize_requires_action.json"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	const thisPkg = "zoikonex/integration-ecosystem/internal/adapter/stripe"
	seen := map[reflect.Type]bool{}
	var walk func(reflect.Type, string)
	walk = func(ty reflect.Type, path string) {
		for ty.Kind() == reflect.Ptr || ty.Kind() == reflect.Slice || ty.Kind() == reflect.Array {
			ty = ty.Elem()
		}
		if ty.Kind() == reflect.Map {
			walk(ty.Elem(), path+"[]")
			return
		}
		if seen[ty] {
			return
		}
		seen[ty] = true
		if ty.PkgPath() == thisPkg {
			t.Errorf("%s is of Stripe-declared type %s: ED-2026-08 §6 forbids a supplier model northbound", path, ty)
		}
		if ty.Kind() == reflect.Struct {
			for i := 0; i < ty.NumField(); i++ {
				f := ty.Field(i)
				walk(f.Type, path+"."+f.Name)
			}
		}
	}
	walk(reflect.TypeOf(out), "response")

	// And the same for the error path.
	_, err = New().Parse(context.Background(), pc.OpPaymentAuthorize, 402, fixture(t, "error_card_declined.json"))
	var canonical *pc.Error
	if !asCanonical(err, &canonical) {
		t.Fatalf("error path returned %T, not *providercontract.Error", err)
	}
	walk(reflect.TypeOf(canonical), "error")
}

// The serialised response is what a tenant actually sees, so it is checked
// directly for provider vocabulary rather than trusting the Go types alone.
func TestSerialisedResponseNamesNoProviderField(t *testing.T) {
	out, err := New().Parse(context.Background(), pc.OpPaymentAuthorize, 200, fixture(t, "authorize_requires_capture.json"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	body, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	got := strings.ToLower(string(body))

	// Stripe's own field names and object vocabulary. `pi_...` appears as an opaque
	// provider_reference value, which is allowed — a field NAME is not.
	for _, forbidden := range []string{
		"payment_intent", "capture_method", "amount_capturable", "amount_received",
		"last_payment_error", "client_secret", "livemode", "stripe",
	} {
		if strings.Contains(got, forbidden) {
			t.Errorf("canonical response contains provider vocabulary %q: %s", forbidden, body)
		}
	}
}

func TestAdapterDeclaresWhatTheRegistryNeeds(t *testing.T) {
	a := New()
	if a.Capability() != pc.CapabilityPayment {
		t.Errorf("capability = %q, want %q so the gateway can route without the caller naming a provider",
			a.Capability(), pc.CapabilityPayment)
	}
	if a.APIVersion() == "" {
		t.Error("APIVersion is empty; §6.1 requires a pinned provider API version")
	}
	ops := a.Operations()
	if len(ops) != 1 || ops[0] != pc.OpPaymentAuthorize {
		t.Errorf("Operations = %v, want exactly [%q]", ops, pc.OpPaymentAuthorize)
	}
	if cap, err := pc.CapabilityOf(ops[0]); err != nil || cap != a.Capability() {
		t.Errorf("CapabilityOf(%q) = %q, %v — must agree with the adapter's own declaration",
			ops[0], cap, err)
	}
}

// ─── helpers ─────────────────────────────────────────────────────────────────

func assertCanonicalCode(t *testing.T, err error, want pc.ErrorCode) *pc.Error {
	t.Helper()
	if err == nil {
		t.Fatalf("expected a %s error, got nil", want)
	}
	var canonical *pc.Error
	if !asCanonical(err, &canonical) {
		t.Fatalf("error is %T (%v), not *providercontract.Error: a caller cannot classify it", err, err)
	}
	if canonical.Code != want {
		t.Fatalf("code = %q, want %q (error: %v)", canonical.Code, want, err)
	}
	return canonical
}

func asCanonical(err error, target **pc.Error) bool {
	c, ok := err.(*pc.Error)
	if ok {
		*target = c
	}
	return ok
}
