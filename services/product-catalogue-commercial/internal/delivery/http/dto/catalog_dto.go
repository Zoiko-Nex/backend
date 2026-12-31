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
	// CarrierMappingState and Sellable (issue #226) are read-only: sellable is
	// computed from the recorded carrier mapping facts and is always present.
	CarrierMappingState string `json:"carrier_mapping_state,omitempty"`
	Sellable            bool   `json:"sellable"`
}

// CarrierProofResponse is the recorded carrier proof of a mapping.
type CarrierProofResponse struct {
	Reference  string     `json:"reference,omitempty"`
	RecordedAt *time.Time `json:"recorded_at,omitempty"`
	RecordedBy string     `json:"recorded_by,omitempty"`
}

// MappingVerificationResponse is the recorded verification of a mapping.
type MappingVerificationResponse struct {
	VerifiedAt *time.Time `json:"verified_at,omitempty"`
	VerifiedBy string     `json:"verified_by,omitempty"`
}

// EndToEndTestResponse is the recorded end-to-end test of a mapping.
type EndToEndTestResponse struct {
	Result     string     `json:"result"`
	Reference  string     `json:"reference,omitempty"`
	RecordedAt *time.Time `json:"recorded_at,omitempty"`
	RecordedBy string     `json:"recorded_by,omitempty"`
}

// CommercialApprovalResponse is the recorded commercial approval of a mapping.
type CommercialApprovalResponse struct {
	Reference  string     `json:"reference,omitempty"`
	ApprovedAt *time.Time `json:"approved_at,omitempty"`
	ApprovedBy string     `json:"approved_by,omitempty"`
}

// CarrierMappingResponse is a product's carrier mapping and the four facts
// that make it sellable (issue #226).
type CarrierMappingResponse struct {
	ProductID           string                      `json:"product_id"`
	InternalSKU         string                      `json:"internal_sku,omitempty"`
	CarrierCode         string                      `json:"carrier_code,omitempty"`
	BillingCode         string                      `json:"billing_code,omitempty"`
	CarrierMappingState string                      `json:"carrier_mapping_state"`
	Sellable            bool                        `json:"sellable"`
	MissingConditions   []string                    `json:"missing_conditions"`
	CarrierProof        CarrierProofResponse        `json:"carrier_proof"`
	MappingVerification MappingVerificationResponse `json:"mapping_verification"`
	EndToEndTest        EndToEndTestResponse        `json:"end_to_end_test"`
	CommercialApproval  CommercialApprovalResponse  `json:"commercial_approval"`
}

// SellabilityResponse answers whether a product may be sold and provisioned.
type SellabilityResponse struct {
	ProductID           string   `json:"product_id"`
	Status              string   `json:"status"`
	CarrierMappingState string   `json:"carrier_mapping_state"`
	Sellable            bool     `json:"sellable"`
	MissingConditions   []string `json:"missing_conditions"`
}

// VerifiedCarrierCodesResponse carries a product's verified carrier and billing
// codes (issue #230). Only machine callers holding exactly
// catalogue:carrier_codes:read receive it, and only for a VERIFIED, sellable
// mapping of their own tenant and brand.
type VerifiedCarrierCodesResponse struct {
	ProductID           string `json:"product_id"`
	BrandID             string `json:"brand_id"`
	Status              string `json:"status"`
	CarrierMappingState string `json:"carrier_mapping_state"`
	CarrierCode         string `json:"carrier_code"`
	BillingCode         string `json:"billing_code"`
	MappingVerifiedAt   string `json:"mapping_verified_at"`
	MappingFingerprint  string `json:"mapping_fingerprint"`
	FingerprintVersion  int    `json:"fingerprint_version"`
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
