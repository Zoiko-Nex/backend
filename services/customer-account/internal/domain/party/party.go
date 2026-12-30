package party

import (
	"errors"
	"time"
)

var (
	ErrNotFound           = errors.New("party not found")
	ErrInvalidPartyType   = errors.New("invalid party type")
	ErrMissingTenantID    = errors.New("tenant ID is required")
	ErrMissingPartyFields = errors.New("party requires at least a legal name or first+last name — supply via PII vault token, not plaintext")
	ErrMissingPIIToken    = errors.New("pii_token is required — raw PII fields (name, DOB) must be stored in the PII vault (ZN-ADR-013)")
	ErrVersionConflict    = errors.New("optimistic lock conflict: version mismatch (ZN-ADR-004)")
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

// Party is the aggregate root for a legal entity in the ZoikoNex system.
//
// PRIVACY (ZN-ADR-013): All personally identifiable information (name, date of birth,
// legal name, email, phone, address) MUST be stored in the PII vault in the
// identity-tenancy service. This struct holds only a PIIToken reference.
// The raw PII fields (FirstName, LastName, etc.) that existed in the original struct
// are removed — any code that was reading them must call the PII vault API instead.
type Party struct {
	PartyID  string
	TenantID string
	BrandID  string

	// PIIToken is the opaque reference to the PII vault entry.
	// Call identity-tenancy /v1/pii/{token} to retrieve decrypted PII.
	// Populated by the usecase layer after successfully calling the vault store endpoint.
	PIIToken string

	// MaskedName is Name.Masked, "" for a party made before it was kept.
	MaskedName string

	PartyType string
	Status    string

	// Mandatory baseline fields (ZN-ADR-007, Appendix A)
	DataResidencyRegion string
	JurisdictionCode    string
	Version             int // Optimistic locking — increment on every save
	SourceSystem        string
	CausationID         string
	CreatedBy           string
	UpdatedBy           string
	DeletedAt           *time.Time
	DeletedBy           string

	// Tracing
	TraceID       string
	CorrelationID string
	EvidenceID    string

	CreatedAt time.Time
	UpdatedAt time.Time
}

// PartyEvent is the domain event emitted after every state-changing operation.
// It carries all fields required by the canonical event envelope (ZN-ADR-010).
type PartyEvent struct {
	PartyID             string    `json:"party_id"`
	TenantID            string    `json:"tenant_id"`
	BrandID             string    `json:"brand_id"`
	PIIToken            string    `json:"pii_token"`
	EventType           string    `json:"event_type"`
	DataResidencyRegion string    `json:"data_residency_region"`
	JurisdictionCode    string    `json:"jurisdiction_code,omitempty"`
	CausationID         string    `json:"causation_id,omitempty"`
	CorrelationID       string    `json:"correlation_id,omitempty"`
	Timestamp           time.Time `json:"timestamp"`
}

// Validate enforces the invariants of the Party aggregate.
// Called before any persistence operation.
func (p *Party) Validate() error {
	if p.TenantID == "" {
		return ErrMissingTenantID
	}
	if !validPartyTypes[p.PartyType] {
		return ErrInvalidPartyType
	}
	if p.PIIToken == "" {
		return ErrMissingPIIToken
	}
	if p.DataResidencyRegion == "" {
		return errors.New("data_residency_region is required (ZN-ADR-007)")
	}
	return nil
}

// Create initialises a new Party aggregate and returns the creation domain event.
// PIIToken must be obtained from the identity-tenancy PII vault BEFORE calling Create.
func (p *Party) Create(
	id, tenantID, brandID, partyType, piiToken,
	dataResidencyRegion, jurisdictionCode,
	causationID, correlationID, traceID, sourceSystem, createdBy string,
) (*PartyEvent, error) {
	p.PartyID = id
	p.TenantID = tenantID
	p.BrandID = brandID
	p.PartyType = partyType
	p.PIIToken = piiToken
	p.Status = StatusActive
	p.DataResidencyRegion = dataResidencyRegion
	p.JurisdictionCode = jurisdictionCode
	p.Version = 1
	p.SourceSystem = sourceSystem
	p.CausationID = causationID
	p.CorrelationID = correlationID
	p.TraceID = traceID
	p.CreatedBy = createdBy
	p.UpdatedBy = createdBy
	p.CreatedAt = time.Now().UTC()
	p.UpdatedAt = time.Now().UTC()

	if err := p.Validate(); err != nil {
		return nil, err
	}

	return &PartyEvent{
		PartyID:             p.PartyID,
		TenantID:            p.TenantID,
		BrandID:             p.BrandID,
		PIIToken:            p.PIIToken,
		EventType:           "customer.party.created.v1",
		DataResidencyRegion: p.DataResidencyRegion,
		JurisdictionCode:    p.JurisdictionCode,
		CausationID:         p.CausationID,
		CorrelationID:       p.CorrelationID,
		Timestamp:           p.CreatedAt,
	}, nil
}

// UpdatePIIToken replaces the PIIToken when the vault re-keys or the subject updates
// their PII. Raw PII is NEVER passed through this method.
func (p *Party) UpdatePIIToken(newToken, causationID, updatedBy string) (*PartyEvent, error) {
	if newToken == "" {
		return nil, ErrMissingPIIToken
	}
	p.PIIToken = newToken
	p.CausationID = causationID
	p.UpdatedBy = updatedBy
	p.Version++
	p.UpdatedAt = time.Now().UTC()
	return &PartyEvent{
		PartyID: p.PartyID, TenantID: p.TenantID, BrandID: p.BrandID,
		PIIToken: p.PIIToken, EventType: "customer.party.pii_token_updated.v1",
		DataResidencyRegion: p.DataResidencyRegion, CausationID: p.CausationID,
		CorrelationID: p.CorrelationID, Timestamp: p.UpdatedAt,
	}, nil
}

// Suspend suspends the party. A suspended party cannot transact.
func (p *Party) Suspend(causationID, reason, updatedBy string) (*PartyEvent, error) {
	if p.Status != StatusActive {
		return nil, errors.New("party.Suspend: only ACTIVE parties can be suspended")
	}
	p.Status = StatusSuspended
	p.CausationID = causationID
	p.UpdatedBy = updatedBy
	p.Version++
	p.UpdatedAt = time.Now().UTC()
	return &PartyEvent{
		PartyID: p.PartyID, TenantID: p.TenantID, BrandID: p.BrandID,
		PIIToken: p.PIIToken, EventType: "customer.party.suspended.v1",
		DataResidencyRegion: p.DataResidencyRegion, CausationID: p.CausationID,
		CorrelationID: p.CorrelationID, Timestamp: p.UpdatedAt,
	}, nil
}

// Reactivate reactivates a suspended party.
func (p *Party) Reactivate(causationID, updatedBy string) (*PartyEvent, error) {
	if p.Status != StatusSuspended {
		return nil, errors.New("party.Reactivate: only SUSPENDED parties can be reactivated")
	}
	p.Status = StatusActive
	p.CausationID = causationID
	p.UpdatedBy = updatedBy
	p.Version++
	p.UpdatedAt = time.Now().UTC()
	return &PartyEvent{
		PartyID: p.PartyID, TenantID: p.TenantID, BrandID: p.BrandID,
		PIIToken: p.PIIToken, EventType: "customer.party.reactivated.v1",
		DataResidencyRegion: p.DataResidencyRegion, CausationID: p.CausationID,
		CorrelationID: p.CorrelationID, Timestamp: p.UpdatedAt,
	}, nil
}

// MarkErased is called when a privacy erasure request is processed for this party's subject.
// After this, PIIToken resolves to SHREDDED in the vault — PII is unreadable.
// The Party record itself and its events remain for financial audit continuity.
func (p *Party) MarkErased(causationID, updatedBy string) (*PartyEvent, error) {
	p.Status = StatusInactive
	p.CausationID = causationID
	p.UpdatedBy = updatedBy
	p.Version++
	p.UpdatedAt = time.Now().UTC()
	return &PartyEvent{
		PartyID: p.PartyID, TenantID: p.TenantID, BrandID: p.BrandID,
		PIIToken: p.PIIToken, EventType: "customer.party.erased.v1",
		DataResidencyRegion: p.DataResidencyRegion, CausationID: p.CausationID,
		CorrelationID: p.CorrelationID, Timestamp: p.UpdatedAt,
	}, nil
}
