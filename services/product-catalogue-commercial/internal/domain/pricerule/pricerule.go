package pricerule

import (
	"errors"
	"time"
)

var (
	ErrMissingTenantID  = errors.New("tenant ID is required")
	ErrMissingProductID = errors.New("product ID is required")
	ErrInvalidAmount    = errors.New("amount must be non-negative")
	ErrMissingCurrency  = errors.New("currency code is required")
)

// PriceRule stores money as integer minor units (e.g. cents for USD)
// per ADR-005 (exact money standard). Every amount carries ISO 4217 currency.
type PriceRule struct {
	PriceRuleID      string
	ProductID        string
	OfferID          string // optional — rule may apply at product or offer level
	TenantID         string
	BrandID          string
	CountryCode      string
	JurisdictionCode string
	// AmountMinorUnits is the price in the smallest currency unit (e.g. cents).
	// Never use float — this is the ADR-005 money standard.
	AmountMinorUnits int64
	CurrencyCode     string
	RoundingPolicyID string
	ChargeStructure  string
	BillingPeriod    string // e.g. MONTHLY, ANNUAL, ONE_TIME
	CatalogVersionID string
	PolicyVersionID  string
	EffectiveFrom    time.Time
	EffectiveTo      *time.Time
	TraceID          string
	CorrelationID    string
	EvidenceID       string
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

type PriceRuleEvent struct {
	PriceRuleID string    `json:"price_rule_id"`
	ProductID   string    `json:"product_id"`
	TenantID    string    `json:"tenant_id"`
	EventType   string    `json:"event_type"`
	Timestamp   time.Time `json:"timestamp"`
}

func (pr *PriceRule) Validate() error {
	if pr.TenantID == "" {
		return ErrMissingTenantID
	}
	if pr.ProductID == "" {
		return ErrMissingProductID
	}
	if pr.AmountMinorUnits < 0 {
		return ErrInvalidAmount
	}
	if pr.CurrencyCode == "" {
		return ErrMissingCurrency
	}
	return nil
}

func (pr *PriceRule) Create(
	id, productID, offerID, tenantID, brandID, countryCode, jurisdictionCode,
	currencyCode, roundingPolicyID, chargeStructure, billingPeriod,
	catalogVersionID, policyVersionID, traceID, correlationID string,
	amountMinorUnits int64,
	effectiveFrom time.Time,
) (*PriceRuleEvent, error) {
	pr.PriceRuleID = id
	pr.ProductID = productID
	pr.OfferID = offerID
	pr.TenantID = tenantID
	pr.BrandID = brandID
	pr.CountryCode = countryCode
	pr.JurisdictionCode = jurisdictionCode
	pr.AmountMinorUnits = amountMinorUnits
	pr.CurrencyCode = currencyCode
	pr.RoundingPolicyID = roundingPolicyID
	pr.ChargeStructure = chargeStructure
	pr.BillingPeriod = billingPeriod
	pr.CatalogVersionID = catalogVersionID
	pr.PolicyVersionID = policyVersionID
	pr.EffectiveFrom = effectiveFrom
	pr.TraceID = traceID
	pr.CorrelationID = correlationID
	pr.CreatedAt = time.Now().UTC()
	pr.UpdatedAt = time.Now().UTC()

	if err := pr.Validate(); err != nil {
		return nil, err
	}

	return &PriceRuleEvent{
		PriceRuleID: pr.PriceRuleID, ProductID: pr.ProductID,
		TenantID: pr.TenantID, EventType: "PriceRuleCreated", Timestamp: pr.CreatedAt,
	}, nil
}

func (pr *PriceRule) Update(amountMinorUnits int64, currencyCode, roundingPolicyID string) (*PriceRuleEvent, error) {
	if amountMinorUnits < 0 {
		return nil, ErrInvalidAmount
	}
	pr.AmountMinorUnits = amountMinorUnits
	pr.CurrencyCode = currencyCode
	pr.RoundingPolicyID = roundingPolicyID
	pr.UpdatedAt = time.Now().UTC()
	return &PriceRuleEvent{
		PriceRuleID: pr.PriceRuleID, ProductID: pr.ProductID,
		TenantID: pr.TenantID, EventType: "PriceRuleUpdated", Timestamp: pr.UpdatedAt,
	}, nil
}
