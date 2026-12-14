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
	ProductName     string     `json:"product_name,omitempty"`
	ProductType     string     `json:"product_type,omitempty"`
	ChargingModel   string     `json:"charging_model,omitempty"`
	ChargeStructure string     `json:"charge_structure,omitempty"`
	CurrencyCode    string     `json:"currency_code,omitempty"`
	TaxCategory     string     `json:"tax_category,omitempty"`
	EffectiveFrom   *time.Time `json:"effective_from,omitempty"`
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
	EffectiveTo      *time.Time `json:"effective_to,omitempty"`
	JurisdictionCode string     `json:"jurisdiction_code,omitempty"`
	// The price covers usage_unit_size of usage_unit (USAGE_BASED rules).
	UsageUnit     string `json:"usage_unit,omitempty"`
	UsageUnitSize int64  `json:"usage_unit_size,omitempty"`
}

// CommercialVersionResponse is the pinning provenance an order needs to quote a
// product: which catalog version and policy version were in force when the price
// was agreed.
//
// It is a deliberately separate type from ProductResponse. ZN-ADR-018 keeps
// catalog_version_id and policy_version_id off the product/offer/price-rule
// representations, and that stays true — those are resource representations where
// the fields would be incidental plumbing. Here they are the entire point of the
// resource, requested explicitly by a caller that needs to record provenance.
//
// Why this exists at all: ordering.orders and ordering.order_items both declare
// catalog_version_id NOT NULL and the order domain documents it as mandatory, but
// no API exposed a truthful value. The gap was being filled with a hardcoded
// version string in the admin console, which claimed provenance that did not exist.
type CommercialVersionResponse struct {
	ProductID        string     `json:"product_id"`
	CatalogVersionID string     `json:"catalog_version_id"`
	PolicyVersionID  string     `json:"policy_version_id,omitempty"`
	Status           string     `json:"status,omitempty"`
	EffectiveFrom    *time.Time `json:"effective_from,omitempty"`
	EffectiveTo      *time.Time `json:"effective_to,omitempty"`
}
