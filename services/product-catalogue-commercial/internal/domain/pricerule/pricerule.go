package pricerule

import (
	"errors"
	"strings"
	"time"
)

var (
	ErrMissingTenantID  = errors.New("tenant ID is required")
	ErrMissingProductID = errors.New("product ID is required")
	ErrInvalidAmount    = errors.New("amount must be non-negative")
	ErrMissingCurrency  = errors.New("currency code is required")
	ErrMissingUsageUnit = errors.New("usage_unit is required for a USAGE_BASED price rule")
	ErrInvalidUsageUnit = errors.New("usage_unit must be BYTES, SECONDS, UNITS, MESSAGES or CALLS and usage_unit_size at least 1")
	ErrUsageUnitLocked  = errors.New("usage_unit and usage_unit_size cannot change on a rule that already has them; create a new price rule version")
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
	// UsageUnit and UsageUnitSize say what a USAGE_BASED price is for: the
	// price covers UsageUnitSize of UsageUnit, e.g. BYTES x 1048576 (a MiB) or
	// SECONDS x 60 (a minute). The unit is one of the base units usage
	// records are normalised to, so rating never converts between units.
	UsageUnit        string
	UsageUnitSize    int64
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

// Usage units, matching the units usage-ingestion normalises records to.
var usageUnits = map[string]bool{"BYTES": true, "SECONDS": true, "UNITS": true, "MESSAGES": true, "CALLS": true}

// ChargeStructureUsageBased is the only structure rating computes from a
// per-unit price. TIERED and VOLUME have no tier table yet.
const ChargeStructureUsageBased = "USAGE_BASED"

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
	if pr.UsageUnit != "" && !usageUnits[pr.UsageUnit] {
		return ErrInvalidUsageUnit
	}
	if pr.UsageUnitSize < 1 {
		return ErrInvalidUsageUnit
	}
	if pr.ChargeStructure == ChargeStructureUsageBased && pr.UsageUnit == "" {
		return ErrMissingUsageUnit
	}
	return nil
}

func (pr *PriceRule) Create(
	id, productID, offerID, tenantID, brandID, countryCode, jurisdictionCode,
	currencyCode, roundingPolicyID, chargeStructure, billingPeriod,
	catalogVersionID, policyVersionID, traceID, correlationID string,
	amountMinorUnits int64,
	effectiveFrom time.Time,
	usageUnit string, usageUnitSize int64,
) (*PriceRuleEvent, error) {
	pr.UsageUnit = strings.ToUpper(strings.TrimSpace(usageUnit))
	pr.UsageUnitSize = usageUnitSize
	if pr.UsageUnitSize == 0 {
		pr.UsageUnitSize = 1
	}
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

// Update reprices a rule. usageUnit and usageUnitSize are optional: empty / 0
// keeps the current value. A USAGE_BASED rule created before units existed has
// none, and the database refuses to update it until one is set, so the caller
// must supply it then (ErrMissingUsageUnit) rather than meet a constraint error.
// Once a rule has a unit it is fixed (ErrUsageUnitLocked): changing it would
// silently change what the stored amount means for usage already rated or
// re-rated under the rule. A different unit needs a new rule version.
func (pr *PriceRule) Update(amountMinorUnits int64, currencyCode, roundingPolicyID, usageUnit string, usageUnitSize int64) (*PriceRuleEvent, error) {
	if amountMinorUnits < 0 {
		return nil, ErrInvalidAmount
	}
	unit, size := pr.UsageUnit, pr.UsageUnitSize
	if pr.UsageUnit != "" {
		if u := strings.ToUpper(strings.TrimSpace(usageUnit)); u != "" && u != pr.UsageUnit {
			return nil, ErrUsageUnitLocked
		}
		if usageUnitSize != 0 && usageUnitSize != pr.UsageUnitSize {
			return nil, ErrUsageUnitLocked
		}
	}
	if u := strings.ToUpper(strings.TrimSpace(usageUnit)); u != "" {
		unit = u
	}
	if usageUnitSize != 0 {
		size = usageUnitSize
	}
	if size == 0 {
		size = 1
	}
	if unit != "" && !usageUnits[unit] {
		return nil, ErrInvalidUsageUnit
	}
	if size < 1 {
		return nil, ErrInvalidUsageUnit
	}
	if pr.ChargeStructure == ChargeStructureUsageBased && unit == "" {
		return nil, ErrMissingUsageUnit
	}
	pr.AmountMinorUnits = amountMinorUnits
	pr.CurrencyCode = currencyCode
	pr.RoundingPolicyID = roundingPolicyID
	pr.UsageUnit, pr.UsageUnitSize = unit, size
	pr.UpdatedAt = time.Now().UTC()
	return &PriceRuleEvent{
		PriceRuleID: pr.PriceRuleID, ProductID: pr.ProductID,
		TenantID: pr.TenantID, EventType: "PriceRuleUpdated", Timestamp: pr.UpdatedAt,
	}, nil
}
