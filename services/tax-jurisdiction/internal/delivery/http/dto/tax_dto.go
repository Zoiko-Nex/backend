package dto

import "time"

// TaxDecisionResponse redlines internal engine tracing and platform identifiers.
type TaxDecisionResponse struct {
	ID                      string              `json:"tax_decision_id"`
	JurisdictionCode        string              `json:"jurisdiction_code"`
	CountryCode             string              `json:"country_code"`
	TaxCategory             string              `json:"tax_category"`
	TaxableAmountMinorUnits int64               `json:"taxable_amount_minor_units"`
	TaxAmountMinorUnits     int64               `json:"tax_amount_minor_units"`
	CurrencyCode            string              `json:"currency_code"`
	Breakdown               []BreakdownResponse `json:"tax_breakdown"`
	IsFallback              bool                `json:"is_fallback"`
	ExemptionID             string              `json:"exemption_id,omitempty"`
	DecidedAt               time.Time           `json:"decided_at"`
}

type BreakdownResponse struct {
	Name             string `json:"name"`
	RateBps          int64  `json:"rate_bps"`
	AmountMinorUnits int64  `json:"amount_minor_units"`
}

// PolicyResponse redlines internal audit fields.
type PolicyResponse struct {
	ID                  string         `json:"policy_id"`
	JurisdictionCode    string         `json:"jurisdiction_code"`
	CountryCode         string         `json:"country_code"`
	ProviderName        string         `json:"provider_name"`
	PolicyVersion       string         `json:"policy_version"`
	TaxCategoryMap      map[string]any `json:"tax_category_map"`
	CurrencyCode        string         `json:"currency_code"`
	InvoiceLanguageCode string         `json:"invoice_language_code"`
	Status              string         `json:"status"`
	EffectiveFrom       time.Time      `json:"effective_from"`
	EffectiveTo         *time.Time     `json:"effective_to,omitempty"`
}

// ExemptionResponse redlines internal audit telemetry and platform IDs.
type ExemptionResponse struct {
	ID               string     `json:"exemption_id"`
	CustomerID       string     `json:"customer_id"`
	JurisdictionCode string     `json:"jurisdiction_code"`
	TaxCategory      string     `json:"tax_category,omitempty"`
	CertificateRef   string     `json:"certificate_ref"`
	ExemptionReason  string     `json:"exemption_reason,omitempty"`
	Status           string     `json:"status"`
	ValidFrom        time.Time  `json:"valid_from"`
	ValidTo          *time.Time `json:"valid_to,omitempty"`
}
