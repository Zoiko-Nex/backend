package taxdecision

import (
	"errors"
	"time"

	"zoikonex/tax-jurisdiction/internal/domain/jurisdiction"
)

// ─── Tax Decision Aggregate ─────────────────────────────────────────────────
// Domain 10: Tax & Jurisdiction — Class A (Financial / Legal Truth)
// Append-only. A decision is NEVER edited; a correction is a new decision.
//
// Every determination records: what was taxed, which policy/provider applied,
// the exact amounts (minor units), the breakdown, and whether a fallback rate
// table was used. Billing stores the returned tax_decision_id as proof.

var (
	ErrMissingTenantID     = errors.New("tenant ID is required")
	ErrMissingJurisdiction = errors.New("jurisdiction_code is required")
	ErrMissingAggregate    = errors.New("aggregate_type and aggregate_id are required")
	ErrMissingCategory     = errors.New("tax_category is required")
	ErrMissingCurrency     = errors.New("currency_code is required")
	ErrNegativeAmount      = errors.New("taxable_amount_minor_units must not be negative")
	ErrCurrencyMismatch    = errors.New("request currency does not match the jurisdiction policy currency")
	ErrCategoryNotMapped   = errors.New("tax_category is not mapped in the active jurisdiction policy")
	ErrDecisionNotFound    = errors.New("tax decision not found")
)

const (
	statusRecorded = "RECORDED"
)

// ─── Breakdown ──────────────────────────────────────────────────────────────

// BreakdownComponent is one computed tax line on a decision.
type BreakdownComponent struct {
	Name             string `json:"name"`
	RateBps          int64  `json:"rate_bps"`
	AmountMinorUnits int64  `json:"amount_minor_units"`
}

// ─── TaxDecision Struct ─────────────────────────────────────────────────────

type TaxDecision struct {
	ID                  string `json:"tax_decision_id"`
	TenantID            string `json:"tenant_id"`
	BrandID             string `json:"brand_id"`
	DataResidencyRegion string `json:"data_residency_region"`

	JurisdictionCode string `json:"jurisdiction_code"`
	CountryCode      string `json:"country_code"`

	AggregateType string `json:"aggregate_type"`
	AggregateID   string `json:"aggregate_id"`
	TaxCategory   string `json:"tax_category"`
	UsageType     string `json:"usage_type,omitempty"`

	ProviderName        string         `json:"provider_name"`
	PolicyVersionID     string         `json:"policy_version_id"`
	ProviderRequestID   string         `json:"provider_request_id,omitempty"`
	ProviderRawResponse map[string]any `json:"provider_raw_response,omitempty"`

	TaxableAmountMinorUnits int64  `json:"taxable_amount_minor_units"`
	TaxAmountMinorUnits     int64  `json:"tax_amount_minor_units"`
	CurrencyCode            string `json:"currency_code"`
	RoundingPolicyID        string `json:"rounding_policy_id"`

	Breakdown []BreakdownComponent `json:"tax_breakdown"`

	IsFallback     bool   `json:"is_fallback"`
	FallbackReason string `json:"fallback_reason,omitempty"`
	ExemptionID    string `json:"exemption_id,omitempty"`

	ImmutableAfterStatus string `json:"immutable_after_status"`
	EvidenceID           string `json:"evidence_id,omitempty"`

	CorrelationID string `json:"correlation_id,omitempty"`
	CausationID   string `json:"causation_id,omitempty"`
	TraceID       string `json:"trace_id,omitempty"`

	DecidedAt time.Time `json:"decided_at"`
	Version   int       `json:"version"`
}

// ─── Domain Event (tax.decision.recorded.v1) ────────────────────────────────

type DecisionEvent struct {
	TaxDecisionID           string    `json:"tax_decision_id"`
	TenantID                string    `json:"tenant_id"`
	EventType               string    `json:"event_type"`
	JurisdictionCode        string    `json:"jurisdiction_code"`
	AggregateType           string    `json:"aggregate_type"`
	AggregateID             string    `json:"aggregate_id"`
	TaxCategory             string    `json:"tax_category"`
	TaxableAmountMinorUnits int64     `json:"taxable_amount_minor_units"`
	TaxAmountMinorUnits     int64     `json:"tax_amount_minor_units"`
	CurrencyCode            string    `json:"currency_code"`
	ProviderName            string    `json:"provider_name"`
	PolicyVersionID         string    `json:"policy_version_id"`
	IsFallback              bool      `json:"is_fallback"`
	ExemptionID             string    `json:"exemption_id,omitempty"`
	Timestamp               time.Time `json:"timestamp"`
}

// ─── Determination Request ──────────────────────────────────────────────────

// Request is a determination ask from Billing (or any rateable source).
type Request struct {
	TenantID                string
	BrandID                 string
	AggregateType           string
	AggregateID             string
	TaxCategory             string
	UsageType               string
	TaxableAmountMinorUnits int64
	CurrencyCode            string
	CorrelationID           string
	CausationID             string
	TraceID                 string
}

func (req Request) validate() error {
	if req.TenantID == "" {
		return ErrMissingTenantID
	}
	if req.AggregateType == "" || req.AggregateID == "" {
		return ErrMissingAggregate
	}
	if req.TaxCategory == "" {
		return ErrMissingCategory
	}
	if req.CurrencyCode == "" {
		return ErrMissingCurrency
	}
	if req.TaxableAmountMinorUnits < 0 {
		return ErrNegativeAmount
	}
	return nil
}

// ─── The Engine: Determine ──────────────────────────────────────────────────
// Pure (no I/O). Given the resolved active policy and the request, computes the
// immutable tax decision. The usecase persists it and emits the outbox event.
//
// Provider routing:
//   - Local providers (LOCAL_TABLE/MANUAL/INTERNAL) compute directly.
//   - External providers (SURETAX/CERETAX) require a live integration; absent
//     one, the engine uses the policy's cached rate table and flags is_fallback
//     so revenue assurance can review (matches the schema's is_fallback intent).

func Determine(id string, policy *jurisdiction.JurisdictionPolicy, req Request) (*TaxDecision, *DecisionEvent, error) {
	if err := req.validate(); err != nil {
		return nil, nil, err
	}
	if policy == nil {
		return nil, nil, jurisdiction.ErrPolicyNotFound
	}
	if req.CurrencyCode != policy.CurrencyCode {
		return nil, nil, ErrCurrencyMismatch
	}

	rule, ok := policy.TaxCategoryMap.Lookup(req.TaxCategory)
	if !ok {
		return nil, nil, ErrCategoryNotMapped
	}

	isFallback := jurisdiction.IsExternalProvider(policy.ProviderName)
	fallbackReason := ""
	if isFallback {
		fallbackReason = "external provider " + policy.ProviderName + " not integrated in this environment; used cached policy rate table"
	}

	breakdown := make([]BreakdownComponent, 0, len(rule.Components))
	var totalTax int64
	for _, c := range rule.Components {
		amt := applyRateHalfUp(req.TaxableAmountMinorUnits, c.RateBps)
		breakdown = append(breakdown, BreakdownComponent{
			Name:             c.Name,
			RateBps:          c.RateBps,
			AmountMinorUnits: amt,
		})
		totalTax += amt
	}

	now := time.Now().UTC()
	decision := &TaxDecision{
		ID:                      id,
		TenantID:                req.TenantID,
		BrandID:                 req.BrandID,
		DataResidencyRegion:     policy.DataResidencyRegion,
		JurisdictionCode:        policy.JurisdictionCode,
		CountryCode:             policy.CountryCode,
		AggregateType:           req.AggregateType,
		AggregateID:             req.AggregateID,
		TaxCategory:             req.TaxCategory,
		UsageType:               req.UsageType,
		ProviderName:            policy.ProviderName,
		PolicyVersionID:         policy.PolicyVersion,
		ProviderRequestID:       id, // synthetic provider request id in dev
		ProviderRawResponse:     buildProviderEcho(policy, req, totalTax, isFallback),
		TaxableAmountMinorUnits: req.TaxableAmountMinorUnits,
		TaxAmountMinorUnits:     totalTax,
		CurrencyCode:            req.CurrencyCode,
		RoundingPolicyID:        policy.RoundingPolicyID,
		Breakdown:               breakdown,
		IsFallback:              isFallback,
		FallbackReason:          fallbackReason,
		ImmutableAfterStatus:    statusRecorded,
		CorrelationID:           req.CorrelationID,
		CausationID:             req.CausationID,
		TraceID:                 req.TraceID,
		DecidedAt:               now,
		Version:                 1,
	}

	return decision, decision.event(), nil
}

// ZeroRated produces an exempt (zero-tax) decision tied to a validated
// exemption certificate. Still an immutable Class A record.
func ZeroRated(id string, policy *jurisdiction.JurisdictionPolicy, req Request, exemptionID, exemptionRef string) (*TaxDecision, *DecisionEvent, error) {
	if err := req.validate(); err != nil {
		return nil, nil, err
	}
	if policy == nil {
		return nil, nil, jurisdiction.ErrPolicyNotFound
	}
	if req.CurrencyCode != policy.CurrencyCode {
		return nil, nil, ErrCurrencyMismatch
	}

	now := time.Now().UTC()
	decision := &TaxDecision{
		ID:                      id,
		TenantID:                req.TenantID,
		BrandID:                 req.BrandID,
		DataResidencyRegion:     policy.DataResidencyRegion,
		JurisdictionCode:        policy.JurisdictionCode,
		CountryCode:             policy.CountryCode,
		AggregateType:           req.AggregateType,
		AggregateID:             req.AggregateID,
		TaxCategory:             req.TaxCategory,
		UsageType:               req.UsageType,
		ProviderName:            policy.ProviderName,
		PolicyVersionID:         policy.PolicyVersion,
		ProviderRequestID:       id,
		ProviderRawResponse:     map[string]any{"exempt": true, "certificate_ref": exemptionRef},
		TaxableAmountMinorUnits: req.TaxableAmountMinorUnits,
		TaxAmountMinorUnits:     0,
		CurrencyCode:            req.CurrencyCode,
		RoundingPolicyID:        policy.RoundingPolicyID,
		Breakdown:               []BreakdownComponent{},
		IsFallback:              false,
		ExemptionID:             exemptionID,
		ImmutableAfterStatus:    statusRecorded,
		CorrelationID:           req.CorrelationID,
		CausationID:             req.CausationID,
		TraceID:                 req.TraceID,
		DecidedAt:               now,
		Version:                 1,
	}
	return decision, decision.event(), nil
}

func (d *TaxDecision) event() *DecisionEvent {
	return &DecisionEvent{
		TaxDecisionID:           d.ID,
		TenantID:                d.TenantID,
		EventType:               "TaxDecisionRecorded",
		JurisdictionCode:        d.JurisdictionCode,
		AggregateType:           d.AggregateType,
		AggregateID:             d.AggregateID,
		TaxCategory:             d.TaxCategory,
		TaxableAmountMinorUnits: d.TaxableAmountMinorUnits,
		TaxAmountMinorUnits:     d.TaxAmountMinorUnits,
		CurrencyCode:            d.CurrencyCode,
		ProviderName:            d.ProviderName,
		PolicyVersionID:         d.PolicyVersionID,
		IsFallback:              d.IsFallback,
		ExemptionID:             d.ExemptionID,
		Timestamp:               d.DecidedAt,
	}
}

func buildProviderEcho(policy *jurisdiction.JurisdictionPolicy, req Request, totalTax int64, isFallback bool) map[string]any {
	return map[string]any{
		"provider":         policy.ProviderName,
		"policy_version":   policy.PolicyVersion,
		"is_fallback":      isFallback,
		"taxable_minor":    req.TaxableAmountMinorUnits,
		"tax_minor":        totalTax,
		"currency":         req.CurrencyCode,
		"computed_locally": true,
	}
}

// applyRateHalfUp computes amount * bps / 10000 with HALF_UP rounding on
// non-negative inputs. Pure integer math — no float (ZN-ADR-011).
func applyRateHalfUp(amount, bps int64) int64 {
	if amount <= 0 || bps <= 0 {
		return 0
	}
	num := amount * bps
	q := num / 10000
	if num%10000*2 >= 10000 {
		q++
	}
	return q
}
