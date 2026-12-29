package product

import (
	"errors"
	"time"
)

var (
	ErrInvalidLifecycleTransition = errors.New("invalid product lifecycle state transition")
	ErrInvalidProductType         = errors.New("invalid product type")
	ErrMissingTenantID            = errors.New("tenant ID is required")
	ErrMissingProductName         = errors.New("product name is required")
	ErrMissingCurrencyCode        = errors.New("currency code is required")
)

// Lifecycle states
const (
	StatusDraft      = "DRAFT"
	StatusReview     = "REVIEW"
	StatusActive     = "ACTIVE"
	StatusSuspended  = "SUSPENDED"
	StatusRetired    = "RETIRED"
)

// Product types aligned with Billing Ecosystem Master Guide section 8.3
const (
	TypePrepaid          = "PREPAID"
	TypePostpaid         = "POSTPAID"
	TypeHybrid           = "HYBRID"
	TypeBundle           = "BUNDLE"
	TypeAddon            = "ADDON"
	TypeESIM             = "ESIM"
	TypeIoT              = "IOT"
	TypeDeviceProtection = "DEVICE_PROTECTION"
	TypeVAS              = "VAS"
	TypeWholesale        = "WHOLESALE"
	TypeNetworkAPI       = "NETWORK_API"
)

var validProductTypes = map[string]bool{
	TypePrepaid: true, TypePostpaid: true, TypeHybrid: true,
	TypeBundle: true, TypeAddon: true, TypeESIM: true,
	TypeIoT: true, TypeDeviceProtection: true, TypeVAS: true,
	TypeWholesale: true, TypeNetworkAPI: true,
}

// Charging models per ADR-002 (prepaid/postpaid split)
const (
	ChargingModelOnline  = "ONLINE"   // real-time prepaid OCS
	ChargingModelOffline = "OFFLINE"  // postpaid bill-cycle accumulation
	ChargingModelHybrid  = "HYBRID"
)

// Charge structures per section 7 of the Billing Ecosystem Guide
const (
	ChargeStructureOneTime   = "ONE_TIME"
	ChargeStructureRecurring = "RECURRING"
	ChargeStructureUsage     = "USAGE_BASED"
	ChargeStructureTiered    = "TIERED"
	ChargeStructureVolume    = "VOLUME"
	ChargeStructurePooled    = "POOLED"
)

// Product is the versioned commercial product aggregate root.
// It is the source of truth for what can be sold, at what price,
// in which currency, under which charging model.
type Product struct {
	ProductID        string
	TenantID         string
	BrandID          string
	CountryCode      string
	JurisdictionCode string
	ProductName      string
	ProductType      string
	ChargingModel    string
	ChargeStructure  string
	CurrencyCode     string
	TaxCategory      string
	Status           string
	CatalogVersionID string
	PolicyVersionID  string
	EffectiveFrom    time.Time
	EffectiveTo      *time.Time
	TraceID          string
	CorrelationID    string
	EvidenceID       string
	// Mapping is the carrier mapping and its sellability facts (issue #226).
	Mapping   CarrierMapping
	CreatedAt time.Time
	UpdatedAt time.Time
}

type ProductEvent struct {
	ProductID string `json:"product_id"`
	TenantID  string `json:"tenant_id"`
	BrandID   string `json:"brand_id"`
	EventType string `json:"event_type"`
	Reason    string `json:"reason,omitempty"`
	// Set on carrier mapping events (issue #226).
	CarrierMappingState string    `json:"carrier_mapping_state,omitempty"`
	Sellable            *bool     `json:"sellable,omitempty"`
	Allowances          []Allowance `json:"allowances,omitempty"`
	Timestamp           time.Time `json:"timestamp"`
}

func (p *Product) Validate() error {
	if p.TenantID == "" {
		return ErrMissingTenantID
	}
	if p.ProductName == "" {
		return ErrMissingProductName
	}
	if !validProductTypes[p.ProductType] {
		return ErrInvalidProductType
	}
	if p.CurrencyCode == "" {
		return ErrMissingCurrencyCode
	}
	return nil
}

func (p *Product) Create(
	id, tenantID, brandID, countryCode, jurisdictionCode,
	productName, productType, chargingModel, chargeStructure,
	currencyCode, taxCategory, catalogVersionID, policyVersionID,
	traceID, correlationID string,
	effectiveFrom time.Time,
) (*ProductEvent, error) {
	p.ProductID = id
	p.TenantID = tenantID
	p.BrandID = brandID
	p.CountryCode = countryCode
	p.JurisdictionCode = jurisdictionCode
	p.ProductName = productName
	p.ProductType = productType
	p.ChargingModel = chargingModel
	p.ChargeStructure = chargeStructure
	p.CurrencyCode = currencyCode
	p.TaxCategory = taxCategory
	p.Status = StatusDraft
	p.CatalogVersionID = catalogVersionID
	p.PolicyVersionID = policyVersionID
	p.EffectiveFrom = effectiveFrom
	p.TraceID = traceID
	p.CorrelationID = correlationID
	// Every new product starts UNMAPPED and unsellable (issue #226).
	p.Mapping = NewCarrierMapping()
	p.CreatedAt = time.Now().UTC()
	p.UpdatedAt = time.Now().UTC()

	if err := p.Validate(); err != nil {
		return nil, err
	}

	return &ProductEvent{
		ProductID: p.ProductID, TenantID: p.TenantID, BrandID: p.BrandID,
		EventType: "ProductCreated", Timestamp: p.CreatedAt,
	}, nil
}

func (p *Product) SubmitForReview() (*ProductEvent, error) {
	if p.Status != StatusDraft {
		return nil, ErrInvalidLifecycleTransition
	}
	p.Status = StatusReview
	p.UpdatedAt = time.Now().UTC()
	return &ProductEvent{ProductID: p.ProductID, TenantID: p.TenantID, BrandID: p.BrandID, EventType: "ProductSubmittedForReview", Timestamp: p.UpdatedAt}, nil
}

func (p *Product) Activate() (*ProductEvent, error) {
	if p.Status != StatusReview && p.Status != StatusDraft {
		return nil, ErrInvalidLifecycleTransition
	}
	p.Status = StatusActive
	p.UpdatedAt = time.Now().UTC()
	return &ProductEvent{ProductID: p.ProductID, TenantID: p.TenantID, BrandID: p.BrandID, EventType: "ProductActivated", Timestamp: p.UpdatedAt}, nil
}

func (p *Product) Suspend(reason string) (*ProductEvent, error) {
	if p.Status != StatusActive {
		return nil, ErrInvalidLifecycleTransition
	}
	p.Status = StatusSuspended
	p.UpdatedAt = time.Now().UTC()
	return &ProductEvent{ProductID: p.ProductID, TenantID: p.TenantID, BrandID: p.BrandID, EventType: "ProductSuspended", Reason: reason, Timestamp: p.UpdatedAt}, nil
}

func (p *Product) Retire(reason string) (*ProductEvent, error) {
	if p.Status != StatusActive && p.Status != StatusSuspended {
		return nil, ErrInvalidLifecycleTransition
	}
	p.Status = StatusRetired
	p.UpdatedAt = time.Now().UTC()
	return &ProductEvent{ProductID: p.ProductID, TenantID: p.TenantID, BrandID: p.BrandID, EventType: "ProductRetired", Reason: reason, Timestamp: p.UpdatedAt}, nil
}
