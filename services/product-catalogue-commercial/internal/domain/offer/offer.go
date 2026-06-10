package offer

import (
	"errors"
	"time"
)

var (
	ErrInvalidLifecycleTransition = errors.New("invalid offer lifecycle state transition")
	ErrMissingTenantID            = errors.New("tenant ID is required")
	ErrMissingProductID           = errors.New("product ID is required")
	ErrMissingOfferName           = errors.New("offer name is required")
)

const (
	StatusDraft     = "DRAFT"
	StatusActive    = "ACTIVE"
	StatusExpired   = "EXPIRED"
	StatusRetired   = "RETIRED"
)

// Offer is a commercial bundle of one or more products with pricing,
// eligibility rules, validity, and discount rules attached.
// A single Product may have many Offers across tenants, markets, and time.
type Offer struct {
	OfferID          string
	ProductID        string
	TenantID         string
	BrandID          string
	CountryCode      string
	JurisdictionCode string
	OfferName        string
	Description      string
	EligibilityRules string
	DiscountRules    string
	ContractRules    string
	ValidityDays     int
	Status           string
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

type OfferEvent struct {
	OfferID   string    `json:"offer_id"`
	ProductID string    `json:"product_id"`
	TenantID  string    `json:"tenant_id"`
	BrandID   string    `json:"brand_id"`
	EventType string    `json:"event_type"`
	Reason    string    `json:"reason,omitempty"`
	Timestamp time.Time `json:"timestamp"`
}

func (o *Offer) Validate() error {
	if o.TenantID == "" {
		return ErrMissingTenantID
	}
	if o.ProductID == "" {
		return ErrMissingProductID
	}
	if o.OfferName == "" {
		return ErrMissingOfferName
	}
	return nil
}

func (o *Offer) Create(
	id, productID, tenantID, brandID, countryCode, jurisdictionCode,
	offerName, description, eligibilityRules, discountRules, contractRules,
	catalogVersionID, policyVersionID, traceID, correlationID string,
	validityDays int,
	effectiveFrom time.Time,
) (*OfferEvent, error) {
	o.OfferID = id
	o.ProductID = productID
	o.TenantID = tenantID
	o.BrandID = brandID
	o.CountryCode = countryCode
	o.JurisdictionCode = jurisdictionCode
	o.OfferName = offerName
	o.Description = description
	o.EligibilityRules = eligibilityRules
	o.DiscountRules = discountRules
	o.ContractRules = contractRules
	o.ValidityDays = validityDays
	o.Status = StatusDraft
	o.CatalogVersionID = catalogVersionID
	o.PolicyVersionID = policyVersionID
	o.EffectiveFrom = effectiveFrom
	o.TraceID = traceID
	o.CorrelationID = correlationID
	o.CreatedAt = time.Now().UTC()
	o.UpdatedAt = time.Now().UTC()

	if err := o.Validate(); err != nil {
		return nil, err
	}

	return &OfferEvent{
		OfferID: o.OfferID, ProductID: o.ProductID, TenantID: o.TenantID, BrandID: o.BrandID,
		EventType: "OfferCreated", Timestamp: o.CreatedAt,
	}, nil
}

func (o *Offer) Activate() (*OfferEvent, error) {
	if o.Status != StatusDraft {
		return nil, ErrInvalidLifecycleTransition
	}
	o.Status = StatusActive
	o.UpdatedAt = time.Now().UTC()
	return &OfferEvent{OfferID: o.OfferID, ProductID: o.ProductID, TenantID: o.TenantID, BrandID: o.BrandID, EventType: "OfferActivated", Timestamp: o.UpdatedAt}, nil
}

func (o *Offer) Expire() (*OfferEvent, error) {
	if o.Status != StatusActive {
		return nil, ErrInvalidLifecycleTransition
	}
	o.Status = StatusExpired
	o.UpdatedAt = time.Now().UTC()
	return &OfferEvent{OfferID: o.OfferID, ProductID: o.ProductID, TenantID: o.TenantID, BrandID: o.BrandID, EventType: "OfferExpired", Timestamp: o.UpdatedAt}, nil
}

func (o *Offer) Retire(reason string) (*OfferEvent, error) {
	if o.Status != StatusActive && o.Status != StatusExpired {
		return nil, ErrInvalidLifecycleTransition
	}
	o.Status = StatusRetired
	o.UpdatedAt = time.Now().UTC()
	return &OfferEvent{OfferID: o.OfferID, ProductID: o.ProductID, TenantID: o.TenantID, BrandID: o.BrandID, EventType: "OfferRetired", Reason: reason, Timestamp: o.UpdatedAt}, nil
}
