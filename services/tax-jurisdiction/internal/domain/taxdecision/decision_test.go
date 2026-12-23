package taxdecision

import (
	"errors"
	"testing"

	"zoikonex/tax-jurisdiction/internal/domain/jurisdiction"
)

func validPolicy() *jurisdiction.JurisdictionPolicy {
	return &jurisdiction.JurisdictionPolicy{
		ID:               "pol_1",
		TenantID:         "t1",
		JurisdictionCode: "US-CA",
		CountryCode:      "US",
		ProviderName:     jurisdiction.ProviderLocalTable,
		PolicyVersion:    "v1",
		CurrencyCode:     "USD",
		RoundingPolicyID: "HALF_UP",
		TaxCategoryMap: jurisdiction.CategoryMap{
			"TELECOM_USAGE": jurisdiction.CategoryRule{Components: []jurisdiction.TaxComponent{
				{Name: "federal_excise", RateBps: 300},  // 3%
				{Name: "state_sales", RateBps: 725},     // 7.25%
			}},
			jurisdiction.DefaultCategoryKey: jurisdiction.CategoryRule{Components: []jurisdiction.TaxComponent{
				{Name: "general_sales", RateBps: 500},
			}},
		},
	}
}

func validRequest() Request {
	return Request{
		TenantID:                "t1",
		BrandID:                 "b1",
		AggregateType:           "INVOICE_LINE",
		AggregateID:             "line_1",
		TaxCategory:             "TELECOM_USAGE",
		TaxableAmountMinorUnits: 10000, // $100.00
		CurrencyCode:            "USD",
	}
}

func TestRequest_Validate(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(r *Request)
		wantErr error
	}{
		{name: "valid", mutate: func(r *Request) {}, wantErr: nil},
		{name: "missing tenant", mutate: func(r *Request) { r.TenantID = "" }, wantErr: ErrMissingTenantID},
		{name: "missing aggregate type", mutate: func(r *Request) { r.AggregateType = "" }, wantErr: ErrMissingAggregate},
		{name: "missing aggregate id", mutate: func(r *Request) { r.AggregateID = "" }, wantErr: ErrMissingAggregate},
		{name: "missing category", mutate: func(r *Request) { r.TaxCategory = "" }, wantErr: ErrMissingCategory},
		{name: "missing currency", mutate: func(r *Request) { r.CurrencyCode = "" }, wantErr: ErrMissingCurrency},
		{name: "negative amount", mutate: func(r *Request) { r.TaxableAmountMinorUnits = -1 }, wantErr: ErrNegativeAmount},
		{name: "zero amount is valid", mutate: func(r *Request) { r.TaxableAmountMinorUnits = 0 }, wantErr: nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := validRequest()
			tt.mutate(&r)
			err := r.validate()
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("validate() error = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestDetermine_HappyPath(t *testing.T) {
	policy := validPolicy()
	req := validRequest()

	decision, event, err := Determine("dec_1", policy, req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if decision == nil || event == nil {
		t.Fatalf("expected non-nil decision and event")
	}

	// 3% of 10000 = 300, 7.25% of 10000 = 725 (exact, no rounding needed)
	wantTax := int64(300 + 725)
	if decision.TaxAmountMinorUnits != wantTax {
		t.Errorf("TaxAmountMinorUnits = %d, want %d", decision.TaxAmountMinorUnits, wantTax)
	}
	if decision.TaxableAmountMinorUnits != 10000 {
		t.Errorf("TaxableAmountMinorUnits = %d, want 10000", decision.TaxableAmountMinorUnits)
	}
	if decision.CurrencyCode != "USD" {
		t.Errorf("CurrencyCode = %s, want USD", decision.CurrencyCode)
	}
	if decision.PolicyVersionID != "v1" {
		t.Errorf("PolicyVersionID = %s, want v1 (policy version pinning)", decision.PolicyVersionID)
	}
	if decision.ProviderName != jurisdiction.ProviderLocalTable {
		t.Errorf("ProviderName = %s, want %s", decision.ProviderName, jurisdiction.ProviderLocalTable)
	}
	if decision.IsFallback {
		t.Errorf("expected IsFallback=false for local provider")
	}
	if decision.ImmutableAfterStatus != statusRecorded {
		t.Errorf("ImmutableAfterStatus = %s, want %s", decision.ImmutableAfterStatus, statusRecorded)
	}
	if len(decision.Breakdown) != 2 {
		t.Fatalf("expected 2 breakdown components, got %d", len(decision.Breakdown))
	}
	if decision.Version != 1 {
		t.Errorf("expected Version 1 for newly recorded decision, got %d", decision.Version)
	}
	if decision.DecidedAt.IsZero() {
		t.Errorf("expected DecidedAt to be set")
	}

	// Event mirrors decision (evidencing).
	if event.TaxDecisionID != decision.ID {
		t.Errorf("event.TaxDecisionID = %s, want %s", event.TaxDecisionID, decision.ID)
	}
	if event.TaxAmountMinorUnits != decision.TaxAmountMinorUnits {
		t.Errorf("event tax mismatch: %d vs %d", event.TaxAmountMinorUnits, decision.TaxAmountMinorUnits)
	}
	if event.EventType != "TaxDecisionRecorded" {
		t.Errorf("unexpected event type: %s", event.EventType)
	}
}

func TestDetermine_ZeroTaxJurisdiction(t *testing.T) {
	policy := validPolicy()
	policy.TaxCategoryMap = jurisdiction.CategoryMap{
		"TELECOM_USAGE": jurisdiction.CategoryRule{Components: []jurisdiction.TaxComponent{
			{Name: "zero_rate", RateBps: 0},
		}},
	}
	req := validRequest()

	decision, _, err := Determine("dec_zero", policy, req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if decision.TaxAmountMinorUnits != 0 {
		t.Errorf("expected zero tax, got %d", decision.TaxAmountMinorUnits)
	}
	if len(decision.Breakdown) != 1 || decision.Breakdown[0].AmountMinorUnits != 0 {
		t.Errorf("expected single zero-amount breakdown component, got %+v", decision.Breakdown)
	}
}

func TestDetermine_ZeroTaxableAmount(t *testing.T) {
	policy := validPolicy()
	req := validRequest()
	req.TaxableAmountMinorUnits = 0

	decision, _, err := Determine("dec_zero_amt", policy, req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if decision.TaxAmountMinorUnits != 0 {
		t.Errorf("expected zero tax on zero taxable amount, got %d", decision.TaxAmountMinorUnits)
	}
}

func TestDetermine_UsesDefaultCategoryFallback(t *testing.T) {
	policy := validPolicy()
	req := validRequest()
	req.TaxCategory = "UNMAPPED_CATEGORY"

	decision, _, err := Determine("dec_2", policy, req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// DEFAULT rule = 5% of 10000 = 500
	if decision.TaxAmountMinorUnits != 500 {
		t.Errorf("expected default rate tax 500, got %d", decision.TaxAmountMinorUnits)
	}
	if decision.TaxCategory != "UNMAPPED_CATEGORY" {
		t.Errorf("expected requested category preserved on decision, got %s", decision.TaxCategory)
	}
}

func TestDetermine_CategoryNotMappedAndNoDefault(t *testing.T) {
	policy := validPolicy()
	policy.TaxCategoryMap = jurisdiction.CategoryMap{
		"TELECOM_USAGE": jurisdiction.CategoryRule{Components: []jurisdiction.TaxComponent{{Name: "x", RateBps: 100}}},
	}
	req := validRequest()
	req.TaxCategory = "UNMAPPED_CATEGORY"

	_, _, err := Determine("dec_3", policy, req)
	if !errors.Is(err, ErrCategoryNotMapped) {
		t.Fatalf("expected ErrCategoryNotMapped, got %v", err)
	}
}

func TestDetermine_NilPolicy(t *testing.T) {
	req := validRequest()
	_, _, err := Determine("dec_4", nil, req)
	if !errors.Is(err, jurisdiction.ErrPolicyNotFound) {
		t.Fatalf("expected ErrPolicyNotFound, got %v", err)
	}
}

func TestDetermine_CurrencyMismatch(t *testing.T) {
	policy := validPolicy()
	req := validRequest()
	req.CurrencyCode = "EUR" // policy is USD

	_, _, err := Determine("dec_5", policy, req)
	if !errors.Is(err, ErrCurrencyMismatch) {
		t.Fatalf("expected ErrCurrencyMismatch, got %v", err)
	}
}

func TestDetermine_InvalidRequestPropagatesValidationError(t *testing.T) {
	policy := validPolicy()
	req := validRequest()
	req.TaxableAmountMinorUnits = -500

	_, _, err := Determine("dec_6", policy, req)
	if !errors.Is(err, ErrNegativeAmount) {
		t.Fatalf("expected ErrNegativeAmount, got %v", err)
	}
}

// An external provider that is not integrated is refused, never answered
// from a cached table as if the provider had answered (backend #112).
func TestDetermine_ExternalProviderNotIntegratedIsRefused(t *testing.T) {
	for _, p := range []string{jurisdiction.ProviderSureTax, jurisdiction.ProviderCereTax} {
		policy := validPolicy()
		policy.ProviderName = p
		if _, _, err := Determine("dec_7", policy, validRequest()); !errors.Is(err, ErrProviderNotIntegrated) {
			t.Errorf("%s: got %v, want ErrProviderNotIntegrated", p, err)
		}
	}
}

// A locally computed decision records no provider request id or response.
func TestDetermine_LocalRecordsNoProviderEcho(t *testing.T) {
	decision, _, err := Determine("dec_8", validPolicy(), validRequest())
	if err != nil {
		t.Fatal(err)
	}
	if decision.ProviderRequestID != "" || decision.ProviderRawResponse != nil {
		t.Errorf("local decision carries provider data: %q %v", decision.ProviderRequestID, decision.ProviderRawResponse)
	}
}

func TestDetermine_HalfUpRoundingBoundary(t *testing.T) {
	// Construct a rate/amount combination that lands exactly on the
	// half-up rounding boundary to verify banker's-vs-half-up behavior.
	// amount=15, bps=3333 => num=49995, q=4 remainder 9995*2=19990>=10000 => round up to 5
	policy := validPolicy()
	policy.TaxCategoryMap = jurisdiction.CategoryMap{
		"TELECOM_USAGE": jurisdiction.CategoryRule{Components: []jurisdiction.TaxComponent{
			{Name: "rounding_test", RateBps: 3333},
		}},
	}
	req := validRequest()
	req.TaxableAmountMinorUnits = 15

	decision, _, err := Determine("dec_round", policy, req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if decision.TaxAmountMinorUnits != 5 {
		t.Errorf("expected half-up rounded tax of 5, got %d", decision.TaxAmountMinorUnits)
	}
}

func TestDetermine_NegativeRateBpsTreatedAsZero(t *testing.T) {
	policy := validPolicy()
	policy.TaxCategoryMap = jurisdiction.CategoryMap{
		"TELECOM_USAGE": jurisdiction.CategoryRule{Components: []jurisdiction.TaxComponent{
			{Name: "bad_negative_rate", RateBps: -100},
		}},
	}
	req := validRequest()

	decision, _, err := Determine("dec_neg", policy, req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if decision.TaxAmountMinorUnits != 0 {
		t.Errorf("expected negative rate to be clamped to zero tax, got %d", decision.TaxAmountMinorUnits)
	}
}

func TestDetermine_MultipleComponentsSumCorrectly(t *testing.T) {
	policy := validPolicy()
	policy.TaxCategoryMap = jurisdiction.CategoryMap{
		"TELECOM_USAGE": jurisdiction.CategoryRule{Components: []jurisdiction.TaxComponent{
			{Name: "a", RateBps: 100},
			{Name: "b", RateBps: 200},
			{Name: "c", RateBps: 50},
		}},
	}
	req := validRequest()
	req.TaxableAmountMinorUnits = 100000

	decision, _, err := Determine("dec_multi", policy, req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// 1% + 2% + 0.5% = 3.5% of 100000 = 3500
	if decision.TaxAmountMinorUnits != 3500 {
		t.Errorf("expected 3500, got %d", decision.TaxAmountMinorUnits)
	}
	if len(decision.Breakdown) != 3 {
		t.Fatalf("expected 3 breakdown lines, got %d", len(decision.Breakdown))
	}
}

// TestDetermine_PolicyVersionPinning verifies that a decision computed against
// one policy version remains unaffected by subsequent changes to the policy
// object — the rule content (rates) was pinned at determination time.
func TestDetermine_PolicyVersionPinning(t *testing.T) {
	policy := validPolicy()
	req := validRequest()

	decisionV1, _, err := Determine("dec_v1", policy, req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	originalTax := decisionV1.TaxAmountMinorUnits
	originalVersionID := decisionV1.PolicyVersionID

	// Simulate a rule change: rates bumped, version incremented — this
	// represents what CreatePolicy+ActivatePolicy would do to supersede.
	policy.PolicyVersion = "v2"
	policy.TaxCategoryMap = jurisdiction.CategoryMap{
		"TELECOM_USAGE": jurisdiction.CategoryRule{Components: []jurisdiction.TaxComponent{
			{Name: "federal_excise", RateBps: 9999},
		}},
	}

	// The already-recorded decision must not change (append-only, immutable).
	if decisionV1.TaxAmountMinorUnits != originalTax {
		t.Errorf("historical decision tax amount mutated: got %d, want %d", decisionV1.TaxAmountMinorUnits, originalTax)
	}
	if decisionV1.PolicyVersionID != originalVersionID {
		t.Errorf("historical decision policy version mutated: got %s, want %s", decisionV1.PolicyVersionID, originalVersionID)
	}

	// A new decision against the updated policy reflects the new rule and a
	// new policy version, proving the two are correctly decoupled.
	decisionV2, _, err := Determine("dec_v2", policy, req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if decisionV2.PolicyVersionID != "v2" {
		t.Errorf("expected new decision to pin v2, got %s", decisionV2.PolicyVersionID)
	}
	if decisionV2.TaxAmountMinorUnits == originalTax {
		t.Errorf("expected new decision tax amount to differ after rule change")
	}
}

func TestZeroRated_HappyPath(t *testing.T) {
	policy := validPolicy()
	req := validRequest()

	decision, event, err := ZeroRated("dec_zr_1", policy, req, "exm_1", "cert-ref-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if decision.TaxAmountMinorUnits != 0 {
		t.Errorf("expected zero tax, got %d", decision.TaxAmountMinorUnits)
	}
	if decision.ExemptionID != "exm_1" {
		t.Errorf("expected ExemptionID set, got %s", decision.ExemptionID)
	}
	if decision.TaxableAmountMinorUnits != req.TaxableAmountMinorUnits {
		t.Errorf("expected taxable amount preserved even when zero-rated")
	}
	if decision.IsFallback {
		t.Errorf("zero-rated decisions must not be flagged as fallback")
	}
	if len(decision.Breakdown) != 0 {
		t.Errorf("expected empty breakdown for zero-rated decision, got %+v", decision.Breakdown)
	}
	if event.ExemptionID != "exm_1" {
		t.Errorf("expected event to carry exemption id")
	}
	if decision.ImmutableAfterStatus != statusRecorded {
		t.Errorf("expected immutable_after_status = RECORDED")
	}
}

func TestZeroRated_NilPolicy(t *testing.T) {
	req := validRequest()
	_, _, err := ZeroRated("dec_zr_2", nil, req, "exm_1", "cert-ref-1")
	if !errors.Is(err, jurisdiction.ErrPolicyNotFound) {
		t.Fatalf("expected ErrPolicyNotFound, got %v", err)
	}
}

func TestZeroRated_CurrencyMismatch(t *testing.T) {
	policy := validPolicy()
	req := validRequest()
	req.CurrencyCode = "GBP"

	_, _, err := ZeroRated("dec_zr_3", policy, req, "exm_1", "cert-ref-1")
	if !errors.Is(err, ErrCurrencyMismatch) {
		t.Fatalf("expected ErrCurrencyMismatch, got %v", err)
	}
}

func TestZeroRated_InvalidRequest(t *testing.T) {
	policy := validPolicy()
	req := validRequest()
	req.TenantID = ""

	_, _, err := ZeroRated("dec_zr_4", policy, req, "exm_1", "cert-ref-1")
	if !errors.Is(err, ErrMissingTenantID) {
		t.Fatalf("expected ErrMissingTenantID, got %v", err)
	}
}

func TestZeroRated_DoesNotRequireCategoryMapping(t *testing.T) {
	// Exempt decisions should not fail even if the category isn't in the map,
	// since no rate lookup happens for a zero-rated decision.
	policy := validPolicy()
	req := validRequest()
	req.TaxCategory = "SOME_UNMAPPED_CATEGORY"

	decision, _, err := ZeroRated("dec_zr_5", policy, req, "exm_1", "cert-ref-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if decision.TaxAmountMinorUnits != 0 {
		t.Errorf("expected zero tax amount")
	}
}

func TestApplyRateHalfUp(t *testing.T) {
	tests := []struct {
		name   string
		amount int64
		bps    int64
		want   int64
	}{
		{name: "zero amount", amount: 0, bps: 500, want: 0},
		{name: "negative amount clamped to zero", amount: -100, bps: 500, want: 0},
		{name: "zero bps", amount: 10000, bps: 0, want: 0},
		{name: "negative bps clamped to zero", amount: 10000, bps: -500, want: 0},
		{name: "exact division no rounding", amount: 10000, bps: 300, want: 300},
		{name: "rounds up at half boundary", amount: 15, bps: 3333, want: 5},
		{name: "rounds down below half", amount: 3, bps: 100, want: 0},
		{name: "large amount", amount: 100_000_000, bps: 1975, want: 19_750_000},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := applyRateHalfUp(tt.amount, tt.bps)
			if got != tt.want {
				t.Errorf("applyRateHalfUp(%d, %d) = %d, want %d", tt.amount, tt.bps, got, tt.want)
			}
		})
	}
}
