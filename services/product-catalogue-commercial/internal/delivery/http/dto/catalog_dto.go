package dto

import "time"

type CatalogBaseResponse struct {
	ID        string     `json:"id,omitempty"`
	Status    string     `json:"status,omitempty"`
	Version   string     `json:"version,omitempty"`
	CreatedAt *time.Time `json:"created_at,omitempty"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

type ProductResponse struct {
	CatalogBaseResponse
	ProductName      string     `json:"product_name,omitempty"`
	ProductType      string     `json:"product_type,omitempty"`
	ChargingModel    string     `json:"charging_model,omitempty"`
	ChargeStructure  string     `json:"charge_structure,omitempty"`
	CurrencyCode     string     `json:"currency_code,omitempty"`
	TaxCategory      string     `json:"tax_category,omitempty"`
	EffectiveFrom    *time.Time `json:"effective_from,omitempty"`
}

type OfferResponse struct {
	CatalogBaseResponse
	ProductID        string     `json:"product_id,omitempty"`
	OfferName        string     `json:"offer_name,omitempty"`
	Description      string     `json:"description,omitempty"`
	EligibilityRules string     `json:"eligibility_rules,omitempty"`
	DiscountRules    string     `json:"discount_rules,omitempty"`
	ContractRules    string     `json:"contract_rules,omitempty"`
	ValidityDays     int        `json:"validity_days,omitempty"`
	EffectiveFrom    *time.Time `json:"effective_from,omitempty"`
}

type PriceRuleResponse struct {
	CatalogBaseResponse
	ProductID        string     `json:"product_id,omitempty"`
	OfferID          string     `json:"offer_id,omitempty"`
	AmountMinorUnits int64      `json:"amount_minor_units,omitempty"`
	CurrencyCode     string     `json:"currency_code,omitempty"`
	ChargeStructure  string     `json:"charge_structure,omitempty"`
	BillingPeriod    string     `json:"billing_period,omitempty"`
	EffectiveFrom    *time.Time `json:"effective_from,omitempty"`
}
