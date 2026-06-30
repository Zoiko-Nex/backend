package rating

import (
	"errors"
	"math"
	"time"
)

var (
	ErrNotFound         = errors.New("rated record not found")
	ErrMissingRate      = errors.New("rate_per_unit must be >= 0")
	ErrMissingCurrency  = errors.New("currency_code is required")
	ErrMissingUsageType = errors.New("usage_type is required")
)

// RatedRecord is the output of the rating engine for a single normalised record.
// All monetary values are in minor units (ADR-011 — never float).
type RatedRecord struct {
	ID                    string    `json:"id"`
	NormalisedID          string    `json:"normalised_id"`
	RawRecordID           string    `json:"raw_record_id"`
	TenantID              string    `json:"tenant_id"`
	BrandID               string    `json:"brand_id"`
	JurisdictionCode      string    `json:"jurisdiction_code,omitempty"`

	// Billability
	IsBillable          bool   `json:"is_billable"`
	NonBillableReason   string `json:"non_billable_reason,omitempty"`

	// Product context
	ProductID          string `json:"product_id,omitempty"`
	CatalogVersionID   string `json:"catalog_version_id,omitempty"`
	ChargeCode         string `json:"charge_code,omitempty"`

	// Allowance (bundle consumption)
	AllowanceID          string  `json:"allowance_id,omitempty"`
	AllowanceConsumed    float64 `json:"allowance_consumed,omitempty"`
	AllowanceUnit        string  `json:"allowance_unit,omitempty"`

	// Rate & charge (ADR-011: minor units)
	RatePerUnit              int64   `json:"rate_per_unit"`
	QuantityRated            float64 `json:"quantity_rated"`
	ChargeAmountMinorUnits   int64   `json:"charge_amount_minor_units"`
	CurrencyCode             string  `json:"currency_code"`

	// Tax
	TaxCategory          string `json:"tax_category,omitempty"`
	TaxRateBps           int    `json:"tax_rate_bps"`
	TaxAmountMinorUnits  int64  `json:"tax_amount_minor_units"`

	// Usage type
	UsageType string `json:"usage_type"`

	// Partner cost (MVNO cost from MNO/MVNA)
	PartnerCostMinorUnits int64  `json:"partner_cost_minor_units,omitempty"`
	PartnerCurrencyCode   string `json:"partner_currency_code,omitempty"`
	PartnerID             string `json:"partner_id,omitempty"`

	// Evidence & audit
	EvidenceID    string    `json:"evidence_id,omitempty"`
	RatedBy       string    `json:"rated_by"`
	RatedAt       time.Time `json:"rated_at"`
	CorrelationID string    `json:"correlation_id,omitempty"`
	Version       int       `json:"version"`
	CreatedAt     time.Time `json:"created_at"`
}

// RatingEvent is published to the outbox after rating so billing-invoice can pick it up.
type RatingEvent struct {
	RatedID                string    `json:"rated_id"`
	NormalisedID           string    `json:"normalised_id"`
	RawRecordID            string    `json:"raw_record_id"`
	TenantID               string    `json:"tenant_id"`
	SubscriberID           string    `json:"subscriber_id"`
	AccountID              string    `json:"account_id"`
	CustomerID             string    `json:"customer_id"`
	UsageType              string    `json:"usage_type"`
	IsBillable             bool      `json:"is_billable"`
	ChargeAmountMinorUnits int64     `json:"charge_amount_minor_units"`
	TaxAmountMinorUnits    int64     `json:"tax_amount_minor_units"`
	CurrencyCode           string    `json:"currency_code"`
	ProductID              string    `json:"product_id,omitempty"`
	CatalogVersionID       string    `json:"catalog_version_id,omitempty"`
	AllowanceID            string    `json:"allowance_id,omitempty"`
	AllowanceConsumed      float64   `json:"allowance_consumed,omitempty"`
	EvidenceID             string    `json:"evidence_id,omitempty"`
	RatedAt                time.Time `json:"rated_at"`
}

func Rate(
	normalisedID, rawRecordID, tenantID, brandID, jurisdictionCode,
	productID, catalogVersionID, chargeCode,
	allowanceID, allowanceUnit,
	currencyCode, taxCategory,
	usageType, partnerCurrencyCode, partnerID,
	evidenceID, ratedBy, correlationID string,
	ratePerUnit, partnerCostMinorUnits int64,
	quantityRated, allowanceConsumed float64,
	taxRateBps int,
	isBillable bool,
	nonBillableReason string,
) (*RatedRecord, *RatingEvent, error) {
	if currencyCode == "" {
		return nil, nil, ErrMissingCurrency
	}
	if usageType == "" {
		return nil, nil, ErrMissingUsageType
	}
	if ratePerUnit < 0 {
		return nil, nil, ErrMissingRate
	}
	if ratedBy == "" {
		ratedBy = "SYSTEM"
	}

	// Money is minor units (int64). Round the charge to the nearest minor unit
	// (quantityRated is a fractional quantity, not money), and derive tax with
	// pure integer arithmetic — never float on a monetary value (ADR-011 / §16).
	chargeAmount := int64(math.Round(float64(ratePerUnit) * quantityRated))
	taxAmount := chargeAmount * int64(taxRateBps) / 10000

	now := time.Now().UTC()
	r := &RatedRecord{
		NormalisedID: normalisedID, RawRecordID: rawRecordID,
		TenantID: tenantID, BrandID: brandID, JurisdictionCode: jurisdictionCode,
		IsBillable: isBillable, NonBillableReason: nonBillableReason,
		ProductID: productID, CatalogVersionID: catalogVersionID, ChargeCode: chargeCode,
		AllowanceID: allowanceID, AllowanceConsumed: allowanceConsumed, AllowanceUnit: allowanceUnit,
		RatePerUnit: ratePerUnit, QuantityRated: quantityRated,
		ChargeAmountMinorUnits: chargeAmount, CurrencyCode: currencyCode,
		TaxCategory: taxCategory, TaxRateBps: taxRateBps, TaxAmountMinorUnits: taxAmount,
		UsageType: usageType,
		PartnerCostMinorUnits: partnerCostMinorUnits, PartnerCurrencyCode: partnerCurrencyCode,
		PartnerID: partnerID, EvidenceID: evidenceID,
		RatedBy: ratedBy, RatedAt: now, CorrelationID: correlationID,
		Version: 1, CreatedAt: now,
	}

	event := &RatingEvent{
		NormalisedID:           normalisedID,
		RawRecordID:            rawRecordID,
		TenantID:               tenantID,
		UsageType:              usageType,
		IsBillable:             isBillable,
		ChargeAmountMinorUnits: chargeAmount,
		TaxAmountMinorUnits:    taxAmount,
		CurrencyCode:           currencyCode,
		ProductID:              productID,
		CatalogVersionID:       catalogVersionID,
		AllowanceID:            allowanceID,
		AllowanceConsumed:      allowanceConsumed,
		EvidenceID:             evidenceID,
		RatedAt:                now,
	}
	return r, event, nil
}
