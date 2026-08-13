package providercontract

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// Tests for the canonical contract itself. The money and retryability rules here
// are the ones every adapter inherits, so a defect in this file would be a defect
// in every provider at once.

// ─── Money ────────────────────────────────────────────────────────────────────

func TestMoneyValidateEnforcesTheMoneyStandard(t *testing.T) {
	cases := []struct {
		name    string
		money   Money
		wantErr error
	}{
		{"valid GBP", Money{AmountMinorUnits: 4999, CurrencyCode: "GBP"}, nil},
		{"zero is valid", Money{AmountMinorUnits: 0, CurrencyCode: "USD"}, nil},
		{"lowercase currency", Money{AmountMinorUnits: 1, CurrencyCode: "gbp"}, ErrCurrencyRequired},
		{"mixed case currency", Money{AmountMinorUnits: 1, CurrencyCode: "Gbp"}, ErrCurrencyRequired},
		{"two-letter currency", Money{AmountMinorUnits: 1, CurrencyCode: "GB"}, ErrCurrencyRequired},
		{"four-letter currency", Money{AmountMinorUnits: 1, CurrencyCode: "GBPX"}, ErrCurrencyRequired},
		{"missing currency", Money{AmountMinorUnits: 1}, ErrCurrencyRequired},
		{"negative amount", Money{AmountMinorUnits: -1, CurrencyCode: "GBP"}, ErrAmountNegative},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.money.Validate()
			if !errors.Is(err, tc.wantErr) {
				t.Errorf("Validate() = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

// The rule §4.5 and §6.1 both state: an adapter may transform representation but
// must not alter the economic amount.
func TestAssertPreservedAcceptsRepresentationChangesAndRejectsValueChanges(t *testing.T) {
	base := Money{AmountMinorUnits: 4999, CurrencyCode: "GBP", RoundingPolicyID: "rp_half_up_2"}

	cases := []struct {
		name    string
		after   Money
		wantErr bool
	}{
		{"identical", base, false},
		{
			// A provider that echoes currency in lower case has changed representation,
			// not value, so this must pass — otherwise every such adapter would need to
			// work around the check.
			name:  "currency case differs",
			after: Money{AmountMinorUnits: 4999, CurrencyCode: "gbp"},
		},
		{
			// Rounding policy is provenance, not the amount. A provider will not echo it.
			name:  "rounding policy dropped by the provider",
			after: Money{AmountMinorUnits: 4999, CurrencyCode: "GBP"},
		},
		{"amount changed", Money{AmountMinorUnits: 4998, CurrencyCode: "GBP"}, true},
		{"off by a factor of 100", Money{AmountMinorUnits: 49, CurrencyCode: "GBP"}, true},
		{"currency substituted", Money{AmountMinorUnits: 4999, CurrencyCode: "USD"}, true},
		{"empty response amount", Money{}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := AssertPreserved(base, tc.after)
			if tc.wantErr {
				if !errors.Is(err, ErrAmountAltered) {
					t.Fatalf("AssertPreserved() = %v, want ErrAmountAltered", err)
				}
				// The message must name both values, or a support engineer cannot tell
				// what changed.
				if !strings.Contains(err.Error(), "4999") {
					t.Errorf("message %q does not name the expected amount", err)
				}
			} else if err != nil {
				t.Errorf("AssertPreserved() = %v, want nil", err)
			}
		})
	}
}

// ─── Error taxonomy ───────────────────────────────────────────────────────────

// Retryability is derived from the code so two adapters cannot disagree about the
// same canonical failure. The two retryable classes are the only two.
func TestRetryabilityIsDerivedFromTheCode(t *testing.T) {
	retryable := map[ErrorCode]bool{
		ErrCodeRateLimited:         true,
		ErrCodeProviderUnavailable: true,
	}
	all := []ErrorCode{
		ErrCodeDeclined, ErrCodeInvalidRequest, ErrCodeAuthentication,
		ErrCodeRateLimited, ErrCodeProviderUnavailable, ErrCodeDuplicate,
		ErrCodeUnsupported, ErrCodeUnmapped,
	}
	for _, code := range all {
		if got := code.Retryable(); got != retryable[code] {
			t.Errorf("%s.Retryable() = %v, want %v", code, got, retryable[code])
		}
	}

	// The dangerous defaults, stated explicitly because each is a real incident if
	// it flips.
	if ErrCodeDeclined.Retryable() {
		t.Error("a decline must never be retryable: a retry storm against a refused card is a compliance problem")
	}
	if ErrCodeUnmapped.Retryable() {
		t.Error("an unclassified response must not be retryable: retrying could repeat a side effect")
	}
	if ErrCodeDuplicate.Retryable() {
		t.Error("a recognised replay must not be retried: the original already took effect")
	}
}

// An unknown code must not read as retryable — a new code added without thought
// should fail closed.
func TestAnUnknownCodeIsNotRetryable(t *testing.T) {
	if ErrorCode("SOMETHING_NEW").Retryable() {
		t.Error("an unrecognised code defaulted to retryable; it must fail closed")
	}
}

func TestNewErrorSetsRetryabilityFromTheCodeNotTheCaller(t *testing.T) {
	e := NewError(ErrCodeDeclined, "refused", "generic_decline", "Your card was declined.")
	if e.Retryable {
		t.Error("NewError let a decline through as retryable")
	}
	if e.Code != ErrCodeDeclined || e.ProviderCode != "generic_decline" {
		t.Errorf("fields not carried: %+v", e)
	}
	// The provider's own wording is preserved as a separate diagnostic field rather
	// than folded into the canonical message.
	if e.ProviderMessage != "Your card was declined." {
		t.Errorf("provider_message = %q, want the provider's verbatim wording", e.ProviderMessage)
	}

	r := NewError(ErrCodeRateLimited, "throttled", "", "")
	if !r.Retryable {
		t.Error("RATE_LIMITED should be retryable")
	}
}

func TestErrorImplementsErrorAndIsMatchableWithErrorsAs(t *testing.T) {
	var err error = NewError(ErrCodeAuthentication, "credential rejected", "api_key_expired", "Expired API Key")

	var canonical *Error
	if !errors.As(err, &canonical) {
		t.Fatal("errors.As could not extract *Error; callers could not classify it")
	}
	if !strings.Contains(canonical.Error(), "AUTHENTICATION_FAILED") {
		t.Errorf("Error() = %q, want the code in the string", canonical.Error())
	}
	if !strings.Contains(canonical.Error(), "api_key_expired") {
		t.Errorf("Error() = %q, want the provider code for support", canonical.Error())
	}
}

// ─── Request validation ───────────────────────────────────────────────────────

func TestPaymentAuthorizeRequestValidation(t *testing.T) {
	valid := func() *PaymentAuthorizeRequest {
		return &PaymentAuthorizeRequest{
			IdempotencyKey:     "idem_1",
			Amount:             Money{AmountMinorUnits: 100, CurrencyCode: "GBP"},
			PaymentMethodToken: "pm_1",
		}
	}
	if err := valid().Validate(); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*PaymentAuthorizeRequest)
	}{
		// A payment authorization is not safe to repeat, so the key is mandatory —
		// whitespace does not satisfy it.
		{"empty idempotency key", func(r *PaymentAuthorizeRequest) { r.IdempotencyKey = "" }},
		{"whitespace idempotency key", func(r *PaymentAuthorizeRequest) { r.IdempotencyKey = "   " }},
		{"empty payment method token", func(r *PaymentAuthorizeRequest) { r.PaymentMethodToken = "" }},
		{"whitespace payment method token", func(r *PaymentAuthorizeRequest) { r.PaymentMethodToken = "\t" }},
		{"bad currency", func(r *PaymentAuthorizeRequest) { r.Amount.CurrencyCode = "pounds" }},
		{"negative amount", func(r *PaymentAuthorizeRequest) { r.Amount.AmountMinorUnits = -1 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := valid()
			tc.mutate(req)
			assertInvalidRequest(t, req.Validate())
		})
	}
}

func TestTaxCalculateRequestValidation(t *testing.T) {
	valid := func() *TaxCalculateRequest {
		return &TaxCalculateRequest{
			Jurisdiction: "US-CA",
			LineItems: []TaxLineItem{
				{SKU: "plan", Amount: Money{AmountMinorUnits: 3500, CurrencyCode: "USD"}},
			},
		}
	}
	if err := valid().Validate(); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*TaxCalculateRequest)
	}{
		// Jurisdiction is decided by Domain 10 before this call; an adapter must never
		// have to guess it.
		{"no jurisdiction", func(r *TaxCalculateRequest) { r.Jurisdiction = "" }},
		{"whitespace jurisdiction", func(r *TaxCalculateRequest) { r.Jurisdiction = " " }},
		{"no line items", func(r *TaxCalculateRequest) { r.LineItems = nil }},
		{"empty line items", func(r *TaxCalculateRequest) { r.LineItems = []TaxLineItem{} }},
		{"line item with a bad amount", func(r *TaxCalculateRequest) {
			r.LineItems[0].Amount = Money{AmountMinorUnits: -1, CurrencyCode: "USD"}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := valid()
			tc.mutate(req)
			assertInvalidRequest(t, req.Validate())
		})
	}
}

// A validation failure on a specific line must say which line, or a caller with
// fifty line items cannot act on it.
func TestTaxValidationNamesTheOffendingLineItem(t *testing.T) {
	req := &TaxCalculateRequest{
		Jurisdiction: "US-CA",
		LineItems: []TaxLineItem{
			{SKU: "a", Amount: Money{AmountMinorUnits: 100, CurrencyCode: "USD"}},
			{SKU: "b", Amount: Money{AmountMinorUnits: 100, CurrencyCode: "USD"}},
			{SKU: "c", Amount: Money{AmountMinorUnits: -5, CurrencyCode: "USD"}},
		},
	}
	err := req.Validate()
	assertInvalidRequest(t, err)
	if !strings.Contains(err.Error(), "line item 2") {
		t.Errorf("message %q does not identify the offending line", err)
	}
}

// ─── Operations and capabilities ──────────────────────────────────────────────

func TestCapabilityOfCoversEveryDeclaredOperation(t *testing.T) {
	want := map[Operation]Capability{
		OpPaymentAuthorize: CapabilityPayment,
		OpTaxCalculate:     CapabilityTax,
	}
	for op, wantCap := range want {
		got, err := CapabilityOf(op)
		if err != nil {
			t.Errorf("CapabilityOf(%q) errored: %v", op, err)
			continue
		}
		if got != wantCap {
			t.Errorf("CapabilityOf(%q) = %q, want %q", op, got, wantCap)
		}
	}

	// An operation outside the contract must be refused, and the message must name
	// the contract version so a version mismatch is diagnosable.
	_, err := CapabilityOf(Operation("payment.refund"))
	var canonical *Error
	if !errors.As(err, &canonical) || canonical.Code != ErrCodeUnsupported {
		t.Fatalf("CapabilityOf(unknown) = %v, want UNSUPPORTED_OPERATION", err)
	}
	if !strings.Contains(canonical.Message, ContractVersion) {
		t.Errorf("message %q should name contract version %s", canonical.Message, ContractVersion)
	}
}

// ─── Registry ─────────────────────────────────────────────────────────────────

type stubAdapter struct {
	provider   string
	capability Capability
	ops        []Operation
}

func (s stubAdapter) Provider() string       { return s.provider }
func (s stubAdapter) Capability() Capability { return s.capability }
func (s stubAdapter) APIVersion() string     { return "test" }
func (s stubAdapter) Operations() []Operation {
	return s.ops
}
func (s stubAdapter) Build(context.Context, Operation, any) (*ProviderCall, error) {
	return &ProviderCall{}, nil
}
func (s stubAdapter) Parse(context.Context, Operation, int, []byte) (any, error) { return nil, nil }

func TestRegistryRefusesDuplicateRegistration(t *testing.T) {
	r := NewRegistry()
	a := stubAdapter{provider: "stripe", capability: CapabilityPayment, ops: []Operation{OpPaymentAuthorize}}

	if err := r.Register(a); err != nil {
		t.Fatalf("first Register: %v", err)
	}
	// Two adapters for one provider means one is dead code. Failing at startup beats
	// finding out from a mis-shaped request in production.
	if err := r.Register(a); !errors.Is(err, ErrDuplicateAdapter) {
		t.Fatalf("second Register = %v, want ErrDuplicateAdapter", err)
	}
}

// The same provider name may legitimately serve two different capabilities, so
// the key must include the capability.
func TestRegistryKeysOnCapabilityAndProviderTogether(t *testing.T) {
	r := NewRegistry()
	pay := stubAdapter{provider: "acme", capability: CapabilityPayment}
	tax := stubAdapter{provider: "acme", capability: CapabilityTax}

	if err := r.Register(pay); err != nil {
		t.Fatalf("register payment: %v", err)
	}
	if err := r.Register(tax); err != nil {
		t.Fatalf("same provider for a different capability was refused: %v", err)
	}

	got, err := r.Lookup(CapabilityTax, "acme")
	if err != nil {
		t.Fatalf("Lookup: %v", err)
	}
	if got.Capability() != CapabilityTax {
		t.Errorf("Lookup returned the %s adapter, want %s", got.Capability(), CapabilityTax)
	}
}

// Provider names come from operator-entered connector rows, so lookup must not
// depend on how someone typed it.
func TestRegistryLookupIsCaseAndWhitespaceInsensitiveOnProviderName(t *testing.T) {
	r := NewRegistry()
	if err := r.Register(stubAdapter{provider: "Stripe", capability: CapabilityPayment}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	for _, name := range []string{"stripe", "Stripe", "STRIPE", "  stripe  "} {
		if _, err := r.Lookup(CapabilityPayment, name); err != nil {
			t.Errorf("Lookup(%q) failed: %v", name, err)
		}
	}
}

func TestRegistryLookupMissIsAClearError(t *testing.T) {
	r := NewRegistry()
	_, err := r.Lookup(CapabilityPayment, "nobody")
	if !errors.Is(err, ErrNoAdapter) {
		t.Fatalf("Lookup miss = %v, want ErrNoAdapter", err)
	}
	// The message must name both halves of the key, since either could be wrong.
	if !strings.Contains(err.Error(), "nobody") || !strings.Contains(err.Error(), string(CapabilityPayment)) {
		t.Errorf("message %q should name the capability and the provider", err)
	}
}

func TestSupportsChecksTheAdaptersDeclaredOperations(t *testing.T) {
	a := stubAdapter{provider: "stripe", capability: CapabilityPayment, ops: []Operation{OpPaymentAuthorize}}
	if !Supports(a, OpPaymentAuthorize) {
		t.Error("Supports said no for a declared operation")
	}
	if Supports(a, OpTaxCalculate) {
		t.Error("Supports said yes for an undeclared operation; the gateway would call it and fail mid-request")
	}
}

// §6.2 defers routing until a second provider exists, and Providers is what makes
// that condition visible.
func TestProvidersListsRegisteredProvidersPerCapability(t *testing.T) {
	r := NewRegistry()
	for _, a := range []stubAdapter{
		{provider: "stripe", capability: CapabilityPayment},
		{provider: "adyen", capability: CapabilityPayment},
		{provider: "suretax", capability: CapabilityTax},
	} {
		if err := r.Register(a); err != nil {
			t.Fatalf("Register %s: %v", a.provider, err)
		}
	}

	if got := r.Providers(CapabilityPayment); len(got) != 2 {
		t.Errorf("Providers(PAYMENT_GATEWAY) = %v, want 2 entries", got)
	}
	if got := r.Providers(CapabilityTax); len(got) != 1 || got[0] != "suretax" {
		t.Errorf("Providers(TAX_PROVIDER) = %v, want [suretax]", got)
	}
	if got := r.Providers(CapabilityKYC); len(got) != 0 {
		t.Errorf("Providers(KYC_VENDOR) = %v, want empty", got)
	}
}

// ─── helpers ─────────────────────────────────────────────────────────────────

func assertInvalidRequest(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("expected an INVALID_REQUEST error, got nil")
	}
	var canonical *Error
	if !errors.As(err, &canonical) {
		t.Fatalf("error is %T (%v), not *Error", err, err)
	}
	if canonical.Code != ErrCodeInvalidRequest {
		t.Fatalf("code = %q, want INVALID_REQUEST", canonical.Code)
	}
	if canonical.Retryable {
		t.Error("a malformed request is not fixed by retrying it")
	}
}
