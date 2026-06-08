package party

import (
	"errors"
	"time"
)

var (
	ErrInvalidPartyType   = errors.New("invalid party type")
	ErrMissingTenantID    = errors.New("tenant ID is required")
	ErrMissingPartyFields = errors.New("party requires at least a legal name or first+last name")
)

const (
	TypeIndividual = "INDIVIDUAL"
	TypeBusiness   = "BUSINESS"
	TypeGovernment = "GOVERNMENT"
	TypePartner    = "PARTNER"
	TypeReseller   = "RESELLER"

	StatusActive    = "ACTIVE"
	StatusInactive  = "INACTIVE"
	StatusSuspended = "SUSPENDED"
)

var validPartyTypes = map[string]bool{
	TypeIndividual: true,
	TypeBusiness:   true,
	TypeGovernment: true,
	TypePartner:    true,
	TypeReseller:   true,
}

type Party struct {
	PartyID       string
	TenantID      string
	BrandID       string
	PartyType     string
	FirstName     string
	MiddleName    string
	LastName      string
	LegalName     string
	DateOfBirth   *time.Time
	Status        string
	TraceID       string
	CorrelationID string
	EvidenceID    string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

type PartyEvent struct {
	PartyID   string    `json:"party_id"`
	TenantID  string    `json:"tenant_id"`
	BrandID   string    `json:"brand_id"`
	EventType string    `json:"event_type"`
	Timestamp time.Time `json:"timestamp"`
}

func (p *Party) Validate() error {
	if p.TenantID == "" {
		return ErrMissingTenantID
	}
	if !validPartyTypes[p.PartyType] {
		return ErrInvalidPartyType
	}
	if p.LegalName == "" && (p.FirstName == "" || p.LastName == "") {
		return ErrMissingPartyFields
	}
	return nil
}

func (p *Party) Create(id, tenantID, brandID, partyType, firstName, middleName, lastName, legalName string, dob *time.Time, traceID, correlationID string) (*PartyEvent, error) {
	p.PartyID = id
	p.TenantID = tenantID
	p.BrandID = brandID
	p.PartyType = partyType
	p.FirstName = firstName
	p.MiddleName = middleName
	p.LastName = lastName
	p.LegalName = legalName
	p.DateOfBirth = dob
	p.Status = StatusActive
	p.TraceID = traceID
	p.CorrelationID = correlationID
	p.CreatedAt = time.Now().UTC()
	p.UpdatedAt = time.Now().UTC()

	if err := p.Validate(); err != nil {
		return nil, err
	}

	return &PartyEvent{
		PartyID:   p.PartyID,
		TenantID:  p.TenantID,
		BrandID:   p.BrandID,
		EventType: "PartyCreated",
		Timestamp: p.CreatedAt,
	}, nil
}

func (p *Party) Update(firstName, middleName, lastName, legalName string) (*PartyEvent, error) {
	p.FirstName = firstName
	p.MiddleName = middleName
	p.LastName = lastName
	p.LegalName = legalName
	p.UpdatedAt = time.Now().UTC()

	if err := p.Validate(); err != nil {
		return nil, err
	}

	return &PartyEvent{
		PartyID:   p.PartyID,
		TenantID:  p.TenantID,
		BrandID:   p.BrandID,
		EventType: "PartyUpdated",
		Timestamp: p.UpdatedAt,
	}, nil
}
