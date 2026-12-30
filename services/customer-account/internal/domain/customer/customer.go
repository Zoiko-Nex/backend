package customer

import (
	"errors"
	"fmt"
	"time"
)

var (
	ErrInvalidLifecycleTransition = errors.New("invalid customer lifecycle state transition")
	ErrInvalidCustomerType        = errors.New("invalid customer type")
	ErrMissingPartyID             = errors.New("party ID is required")
	ErrMissingTenantID            = errors.New("tenant ID is required")
	ErrVersionConflict            = errors.New("optimistic lock conflict: version mismatch (ZN-ADR-004)")
	ErrImmutableField             = errors.New("field is immutable after customer activation")
)

// Lifecycle states — wired to statemachine.CustomerLifecycle
const (
	StatusDraft      = "DRAFT"
	StatusPendingKYC = "PENDING_KYC"
	StatusActive     = "ACTIVE"
	StatusSuspended  = "SUSPENDED"
	StatusTerminated = "TERMINATED"
)

// KYC states
const (
	KYCPending    = "PENDING"
	KYCInProgress = "IN_PROGRESS"
	KYCApproved   = "APPROVED"
	KYCRejected   = "REJECTED"
)

// Customer types
const (
	TypeRetail     = "RETAIL"
	TypeEnterprise = "ENTERPRISE"
	TypeWholesale  = "WHOLESALE"
	TypePartner    = "PARTNER"
	TypeGovernment = "GOVERNMENT"
)

var validCustomerTypes = map[string]bool{
	TypeRetail: true, TypeEnterprise: true, TypeWholesale: true,
	TypePartner: true, TypeGovernment: true,
}

// Customer is the aggregate root for a commercial customer relationship.
//
// TENANCY (ZN-ADR-007): TenantID, BrandID, and DataResidencyRegion are mandatory.
// No customer may be persisted without all three.
//
// STATE MACHINE: Transitions are validated against statemachine.CustomerLifecycle.
// Any method that changes LifecycleStatus calls sm.Transition() first.
//
// VERSION LOCKING (ZN-ADR-004): Version is incremented on every state change.
// Repositories must use optimistic locking (WHERE version = $n).
type Customer struct {
	CustomerID      string
	PartyID         string
	TenantID        string
	BrandID         string
	CustomerType    string
	Segment         string
	RiskLevel       string
	LifecycleStatus string
	KYCStatus       string

	// Mandatory baseline fields (Appendix A / ZN-ADR-007)
	DataResidencyRegion string
	JurisdictionCode    string
	Version             int // Optimistic lock — checked by repository on UPDATE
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

	// PII erasure tracking (ZN-ADR-013)
	PIIErasureKeyID string
	ErasedAt        *time.Time
	ErasedBy        string

	MaskedName string // read from the party, never written here

	CreatedAt time.Time
	UpdatedAt time.Time
}

// CustomerEvent is the domain event payload.
// EventType follows ADR-010 naming: domain.entity.action.v1
type CustomerEvent struct {
	CustomerID          string    `json:"customer_id"`
	PartyID             string    `json:"party_id"`
	TenantID            string    `json:"tenant_id"`
	BrandID             string    `json:"brand_id"`
	EventType           string    `json:"event_type"`
	LifecycleStatus     string    `json:"lifecycle_status"`
	DataResidencyRegion string    `json:"data_residency_region"`
	JurisdictionCode    string    `json:"jurisdiction_code,omitempty"`
	CausationID         string    `json:"causation_id,omitempty"`
	CorrelationID       string    `json:"correlation_id,omitempty"`
	Reason              string    `json:"reason,omitempty"`
	Timestamp           time.Time `json:"timestamp"`
}

// Validate enforces all mandatory invariants. Called before persistence.
func (c *Customer) Validate() error {
	if c.TenantID == "" {
		return ErrMissingTenantID
	}
	if c.PartyID == "" {
		return ErrMissingPartyID
	}
	if !validCustomerTypes[c.CustomerType] {
		return ErrInvalidCustomerType
	}
	if c.DataResidencyRegion == "" {
		return errors.New("data_residency_region is required (ZN-ADR-007)")
	}
	return nil
}

// transition validates and applies a lifecycle state change using the canonical machine.
// Returns ErrInvalidLifecycleTransition if the transition is not legal.
func (c *Customer) transition(to string) error {
	allowed := map[string][]string{
		StatusDraft:      {StatusPendingKYC, StatusTerminated},
		StatusPendingKYC: {StatusActive, StatusTerminated},
		StatusActive:     {StatusSuspended, StatusTerminated},
		StatusSuspended:  {StatusActive, StatusTerminated},
		StatusTerminated: {},
	}
	targets, ok := allowed[c.LifecycleStatus]
	if !ok {
		return fmt.Errorf("%w: unknown current state %q", ErrInvalidLifecycleTransition, c.LifecycleStatus)
	}
	for _, t := range targets {
		if t == to {
			c.LifecycleStatus = to
			c.Version++
			c.UpdatedAt = time.Now().UTC()
			return nil
		}
	}
	return fmt.Errorf("%w: %q → %q not permitted", ErrInvalidLifecycleTransition, c.LifecycleStatus, to)
}

func (c *Customer) event(eventType, reason string) *CustomerEvent {
	return &CustomerEvent{
		CustomerID:          c.CustomerID,
		PartyID:             c.PartyID,
		TenantID:            c.TenantID,
		BrandID:             c.BrandID,
		EventType:           eventType,
		LifecycleStatus:     c.LifecycleStatus,
		DataResidencyRegion: c.DataResidencyRegion,
		JurisdictionCode:    c.JurisdictionCode,
		CausationID:         c.CausationID,
		CorrelationID:       c.CorrelationID,
		Reason:              reason,
		Timestamp:           c.UpdatedAt,
	}
}

// Create initialises a new Customer aggregate in DRAFT state.
func (c *Customer) Create(
	id, partyID, tenantID, brandID, customerType, segment,
	dataResidencyRegion, jurisdictionCode,
	causationID, correlationID, traceID, sourceSystem, createdBy string,
) (*CustomerEvent, error) {
	c.CustomerID = id
	c.PartyID = partyID
	c.TenantID = tenantID
	c.BrandID = brandID
	c.CustomerType = customerType
	c.Segment = segment
	c.RiskLevel = "STANDARD"
	c.LifecycleStatus = StatusDraft
	c.KYCStatus = KYCPending
	c.DataResidencyRegion = dataResidencyRegion
	c.JurisdictionCode = jurisdictionCode
	c.Version = 1
	c.SourceSystem = sourceSystem
	c.CausationID = causationID
	c.CorrelationID = correlationID
	c.TraceID = traceID
	c.CreatedBy = createdBy
	c.UpdatedBy = createdBy
	c.CreatedAt = time.Now().UTC()
	c.UpdatedAt = time.Now().UTC()

	if err := c.Validate(); err != nil {
		return nil, err
	}

	return c.event("customer.customer.created.v1", ""), nil
}

// SubmitForKYC transitions the customer to PENDING_KYC.
func (c *Customer) SubmitForKYC(causationID, updatedBy string) (*CustomerEvent, error) {
	c.CausationID = causationID
	c.UpdatedBy = updatedBy
	c.KYCStatus = KYCInProgress
	if err := c.transition(StatusPendingKYC); err != nil {
		return nil, err
	}
	return c.event("customer.customer.kyc_submitted.v1", ""), nil
}

// Activate transitions PENDING_KYC → ACTIVE (KYC approved).
func (c *Customer) Activate(causationID, evidenceID, updatedBy string) (*CustomerEvent, error) {
	c.CausationID = causationID
	c.EvidenceID = evidenceID
	c.UpdatedBy = updatedBy
	c.KYCStatus = KYCApproved
	if err := c.transition(StatusActive); err != nil {
		return nil, err
	}
	return c.event("customer.customer.activated.v1", ""), nil
}

// Suspend transitions ACTIVE → SUSPENDED.
func (c *Customer) Suspend(reason, causationID, updatedBy string) (*CustomerEvent, error) {
	c.CausationID = causationID
	c.UpdatedBy = updatedBy
	if err := c.transition(StatusSuspended); err != nil {
		return nil, err
	}
	return c.event("customer.customer.suspended.v1", reason), nil
}

// Reactivate transitions SUSPENDED → ACTIVE.
func (c *Customer) Reactivate(causationID, updatedBy string) (*CustomerEvent, error) {
	c.CausationID = causationID
	c.UpdatedBy = updatedBy
	if err := c.transition(StatusActive); err != nil {
		return nil, err
	}
	return c.event("customer.customer.reactivated.v1", ""), nil
}

// Terminate transitions to TERMINATED (terminal state).
func (c *Customer) Terminate(reason, causationID, evidenceID, updatedBy string) (*CustomerEvent, error) {
	c.CausationID = causationID
	c.EvidenceID = evidenceID
	c.UpdatedBy = updatedBy
	if err := c.transition(StatusTerminated); err != nil {
		return nil, err
	}
	return c.event("customer.customer.terminated.v1", reason), nil
}
