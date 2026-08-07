package tenant

import (
	"errors"
	"regexp"
	"time"
)

// Domain Errors
var (
	ErrInvalidTenantState = errors.New("invalid tenant state transition")
	ErrNoBrands           = errors.New("a tenant must have at least one active brand")
	ErrInvalidDomain      = errors.New("domain suffix must be a valid RFC 1035 hostname")
	ErrImmutableTenantID  = errors.New("tenant ID is strictly immutable")
	ErrInactiveConfig     = errors.New("configurations can only be edited when tenant is active")
	ErrBrandCodeExists    = errors.New("a brand with this code name already exists for this tenant")
)

// Domain States
const (
	StateProvisioned = "Provisioned"
	StateActive      = "Active"
	StateSuspended   = "Suspended"
	StateArchived    = "Archived"
)

// Domain Events
type TenantEvent struct {
	TenantID     string    `json:"tenant_id"`
	EventType    string    `json:"event_type"`
	DomainSuffix string    `json:"domain_suffix,omitempty"`
	BrandID      string    `json:"brand_id,omitempty"`
	Reason       string    `json:"reason,omitempty"`
	Timestamp    time.Time `json:"timestamp"`
}

var domainRegex = regexp.MustCompile(`^([a-zA-Z0-9-]{1,63}\.)+[a-zA-Z]{2,6}$`)

// Validate checks structural invariants of a Brand
func (b *Brand) Validate() error {
	if b.ID == "" {
		return errors.New("brand ID is required")
	}
	if b.Name == "" {
		return errors.New("brand name is required")
	}
	codeRegex := regexp.MustCompile(`^[a-z0-9-]+$`)
	if !codeRegex.MatchString(b.CodeName) {
		return errors.New("brand code name must match alphanumeric and hyphens only")
	}
	return nil
}

// Validate checks structural invariants of a Tenant
func (t *Tenant) Validate() error {
	if t.ID == "" {
		return errors.New("tenant ID is required")
	}
	if t.Name == "" {
		return errors.New("tenant name is required")
	}
	if !domainRegex.MatchString(t.DomainSuffix) {
		return ErrInvalidDomain
	}
	if len(t.Brands) == 0 {
		return ErrNoBrands
	}
	for _, brand := range t.Brands {
		if err := brand.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// State Machine transitions
func (t *Tenant) Provision(id, name, domain string, brands []Brand) (*TenantEvent, error) {
	t.ID = id
	t.Name = name
	t.DomainSuffix = domain
	t.Brands = brands
	t.Status = StateProvisioned
	t.Version = 1
	t.CreatedAt = time.Now().UTC()
	t.UpdatedAt = time.Now().UTC()

	if err := t.Validate(); err != nil {
		return nil, err
	}

	return &TenantEvent{
		TenantID:     t.ID,
		EventType:    "TenantProvisioned",
		DomainSuffix: t.DomainSuffix,
		Timestamp:    t.CreatedAt,
	}, nil
}

func (t *Tenant) Activate() (*TenantEvent, error) {
	if t.Status != StateProvisioned && t.Status != StateSuspended {
		return nil, ErrInvalidTenantState
	}

	t.Status = StateActive
	t.UpdatedAt = time.Now().UTC()

	return &TenantEvent{
		TenantID:     t.ID,
		EventType:    "TenantActivated",
		DomainSuffix: t.DomainSuffix,
		Timestamp:    t.UpdatedAt,
	}, nil
}

func (t *Tenant) Suspend(reason string) (*TenantEvent, error) {
	if t.Status != StateActive {
		return nil, ErrInvalidTenantState
	}

	t.Status = StateSuspended
	t.UpdatedAt = time.Now().UTC()

	return &TenantEvent{
		TenantID:  t.ID,
		EventType: "TenantSuspended",
		Reason:    reason,
		Timestamp: t.UpdatedAt,
	}, nil
}

func (t *Tenant) Reactivate() (*TenantEvent, error) {
	if t.Status != StateSuspended {
		return nil, ErrInvalidTenantState
	}

	t.Status = StateActive
	t.UpdatedAt = time.Now().UTC()

	return &TenantEvent{
		TenantID:  t.ID,
		EventType: "TenantReactivated",
		Timestamp: t.UpdatedAt,
	}, nil
}

func (t *Tenant) Archive() (*TenantEvent, error) {
	if t.Status != StateSuspended {
		return nil, ErrInvalidTenantState
	}

	t.Status = StateArchived
	t.UpdatedAt = time.Now().UTC()

	return &TenantEvent{
		TenantID:  t.ID,
		EventType: "TenantArchived",
		Timestamp: t.UpdatedAt,
	}, nil
}

// AddBrand appends a new brand to an already-provisioned tenant (e.g. a
// multi-brand tenant like "VI Group" adding "Idea" alongside its existing
// "Vodafone" brand). Unlike Provision, this only validates and returns the
// event for the ONE new brand -- it does not touch existing brands, and the
// tenant must already be Active (mirrors EditConfiguration's rule: no
// structural change while Suspended/Archived/Provisioned).
func (t *Tenant) AddBrand(brand Brand) (*TenantEvent, error) {
	if t.Status != StateActive {
		return nil, ErrInactiveConfig
	}
	if err := brand.Validate(); err != nil {
		return nil, err
	}

	t.Brands = append(t.Brands, brand)
	t.UpdatedAt = time.Now().UTC()

	return &TenantEvent{
		TenantID:  t.ID,
		EventType: "BrandAdded",
		BrandID:   brand.ID,
		Timestamp: t.UpdatedAt,
	}, nil
}

// Domain Services
type TenancyDomainService struct{}

func NewTenancyDomainService() *TenancyDomainService {
	return &TenancyDomainService{}
}

func (s *TenancyDomainService) EditConfiguration(t *Tenant, updateFn func() error) error {
	if t.Status != StateActive {
		return ErrInactiveConfig
	}
	return updateFn()
}
