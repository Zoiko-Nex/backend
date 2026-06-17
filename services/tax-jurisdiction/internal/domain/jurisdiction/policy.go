package jurisdiction

import (
	"errors"
	"time"
)

// ─── Jurisdiction Policy Aggregate ──────────────────────────────────────────
// Domain 10: Tax & Jurisdiction — Class B (Operational Truth)
// State-machine controlled. A policy is the versioned set of rules the Tax
// Engine consults to determine tax for a jurisdiction (ZN-ADR P1-7).
//
// Tax rules are NEVER hardcoded in Billing. Billing asks this service, which
// resolves the active policy and records an immutable decision.

var (
	ErrInvalidPolicyState  = errors.New("invalid jurisdiction policy state transition")
	ErrPolicyNotFound      = errors.New("jurisdiction policy not found")
	ErrMissingTenantID     = errors.New("tenant ID is required")
	ErrMissingJurisdiction = errors.New("jurisdiction_code is required")
	ErrMissingCountry      = errors.New("country_code is required")
	ErrMissingCurrency     = errors.New("currency_code is required")
	ErrMissingProvider     = errors.New("provider_name is required")
	ErrInvalidProvider     = errors.New("invalid provider_name")
	ErrInvalidCategoryMap  = errors.New("tax_category_map must contain at least one category")
	ErrPolicyNotEditable   = errors.New("policy can only be edited while in DRAFT")
)

// ─── State Machine ──────────────────────────────────────────────────────────
//   DRAFT → ACTIVE → SUPERSEDED
//
//   DRAFT      : Policy authored, not yet consulted by the engine.
//   ACTIVE     : The single resolvable policy for its jurisdiction.
//   SUPERSEDED : Replaced by a newer ACTIVE policy; retained for audit/re-rating.

const (
	StatusDraft      = "DRAFT"
	StatusActive     = "ACTIVE"
	StatusSuperseded = "SUPERSEDED"
)

var allowedTransitions = map[string][]string{
	StatusDraft:  {StatusActive},
	StatusActive: {StatusSuperseded},
}

// ─── Provider Names ─────────────────────────────────────────────────────────
// External (live) providers are simulated in non-integrated environments: the
// engine falls back to the policy's cached rate table and flags is_fallback.
// Local providers compute directly from the policy with no fallback.

const (
	ProviderSureTax    = "SURETAX"
	ProviderCereTax    = "CERETAX"
	ProviderLocalTable = "LOCAL_TABLE"
	ProviderManual     = "MANUAL"
	ProviderInternal   = "INTERNAL"
)

var validProviders = map[string]bool{
	ProviderSureTax:    true,
	ProviderCereTax:    true,
	ProviderLocalTable: true,
	ProviderManual:     true,
	ProviderInternal:   true,
}

// IsExternalProvider reports whether the provider is a live external service
// (which requires a configured integration; absent one, the engine uses the
// cached rate table as a fallback).
func IsExternalProvider(provider string) bool {
	return provider == ProviderSureTax || provider == ProviderCereTax
}

// ─── Tax Rate Model ─────────────────────────────────────────────────────────
// Rates are expressed in basis points (1 bps = 0.01%) so all math stays in
// integers (ZN-ADR-011 — no floating point in monetary calculation).

// TaxComponent is one line of a jurisdiction's tax (e.g. federal excise).
type TaxComponent struct {
	Name    string `json:"name"`
	RateBps int64  `json:"rate_bps"`
}

// CategoryRule is the set of components applied to a tax category.
type CategoryRule struct {
	Components []TaxComponent `json:"components"`
}

// CategoryMap maps a tax_category (e.g. TELECOM_USAGE) to its rule. The special
// key "DEFAULT" is used when a requested category has no explicit entry.
type CategoryMap map[string]CategoryRule

const DefaultCategoryKey = "DEFAULT"

// Lookup returns the rule for a category, falling back to DEFAULT if present.
func (m CategoryMap) Lookup(category string) (CategoryRule, bool) {
	if rule, ok := m[category]; ok {
		return rule, true
	}
	if rule, ok := m[DefaultCategoryKey]; ok {
		return rule, true
	}
	return CategoryRule{}, false
}

// ─── JurisdictionPolicy Struct ──────────────────────────────────────────────

type JurisdictionPolicy struct {
	ID                  string `json:"policy_id"`
	TenantID            string `json:"tenant_id"`
	BrandID             string `json:"brand_id"`
	DataResidencyRegion string `json:"data_residency_region"`

	JurisdictionCode string `json:"jurisdiction_code"`
	CountryCode      string `json:"country_code"`

	ProviderName  string `json:"provider_name"`
	PolicyVersion string `json:"policy_version"`

	TaxCategoryMap CategoryMap `json:"tax_category_map"`

	CurrencyCode        string `json:"currency_code"`
	InvoiceLanguageCode string `json:"invoice_language_code"`
	InvoiceLocaleCode   string `json:"invoice_locale_code"`
	RoundingPolicyID    string `json:"rounding_policy_id"`

	ReportingDuty       map[string]any `json:"reporting_duty,omitempty"`
	PIIMsisdnClassified bool           `json:"pii_msisdn_classified"`

	Status        string     `json:"status"`
	EffectiveFrom time.Time  `json:"effective_from"`
	EffectiveTo   *time.Time `json:"effective_to,omitempty"`

	CorrelationID string    `json:"correlation_id,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

func (p *JurisdictionPolicy) Validate() error {
	if p.TenantID == "" {
		return ErrMissingTenantID
	}
	if p.JurisdictionCode == "" {
		return ErrMissingJurisdiction
	}
	if p.CountryCode == "" {
		return ErrMissingCountry
	}
	if p.CurrencyCode == "" {
		return ErrMissingCurrency
	}
	if p.ProviderName == "" {
		return ErrMissingProvider
	}
	if !validProviders[p.ProviderName] {
		return ErrInvalidProvider
	}
	if len(p.TaxCategoryMap) == 0 {
		return ErrInvalidCategoryMap
	}
	return nil
}

func canTransition(from, to string) bool {
	targets, ok := allowedTransitions[from]
	if !ok {
		return false
	}
	for _, t := range targets {
		if t == to {
			return true
		}
	}
	return false
}

// ─── Lifecycle ──────────────────────────────────────────────────────────────

func (p *JurisdictionPolicy) Create(
	id, tenantID, brandID, jurisdictionCode, countryCode, providerName, policyVersion, currencyCode string,
	categoryMap CategoryMap,
) error {
	p.ID = id
	p.TenantID = tenantID
	p.BrandID = brandID
	p.JurisdictionCode = jurisdictionCode
	p.CountryCode = countryCode
	p.ProviderName = providerName
	p.PolicyVersion = policyVersion
	p.CurrencyCode = currencyCode
	p.TaxCategoryMap = categoryMap
	p.Status = StatusDraft
	if p.DataResidencyRegion == "" {
		p.DataResidencyRegion = "us-east-1"
	}
	if p.RoundingPolicyID == "" {
		p.RoundingPolicyID = "HALF_UP"
	}
	if p.InvoiceLanguageCode == "" {
		p.InvoiceLanguageCode = "en"
	}
	if p.InvoiceLocaleCode == "" {
		p.InvoiceLocaleCode = "en-US"
	}
	now := time.Now().UTC()
	p.EffectiveFrom = now
	p.CreatedAt = now
	p.UpdatedAt = now

	return p.Validate()
}

// Activate moves a DRAFT policy to ACTIVE. The caller (usecase) is responsible
// for superseding any previously ACTIVE policy for the same jurisdiction.
func (p *JurisdictionPolicy) Activate() error {
	if !canTransition(p.Status, StatusActive) {
		return ErrInvalidPolicyState
	}
	p.Status = StatusActive
	now := time.Now().UTC()
	p.EffectiveFrom = now
	p.UpdatedAt = now
	return nil
}

// Supersede retires an ACTIVE policy.
func (p *JurisdictionPolicy) Supersede() error {
	if !canTransition(p.Status, StatusSuperseded) {
		return ErrInvalidPolicyState
	}
	p.Status = StatusSuperseded
	now := time.Now().UTC()
	p.EffectiveTo = &now
	p.UpdatedAt = now
	return nil
}

// UpdateDraft mutates rule data while the policy is still in DRAFT.
func (p *JurisdictionPolicy) UpdateDraft(providerName, policyVersion, currencyCode string, categoryMap CategoryMap) error {
	if p.Status != StatusDraft {
		return ErrPolicyNotEditable
	}
	if providerName != "" {
		p.ProviderName = providerName
	}
	if policyVersion != "" {
		p.PolicyVersion = policyVersion
	}
	if currencyCode != "" {
		p.CurrencyCode = currencyCode
	}
	if len(categoryMap) > 0 {
		p.TaxCategoryMap = categoryMap
	}
	p.UpdatedAt = time.Now().UTC()
	return p.Validate()
}
