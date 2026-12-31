package sim

import (
	"errors"
	"fmt"
	"time"
)

var (
	ErrInvalidLifecycleTransition = errors.New("invalid SIM lifecycle state transition")
	ErrMissingTenantID            = errors.New("tenant ID is required")
	ErrMissingICCID               = errors.New("ICCID is required")
	ErrVersionConflict            = errors.New("optimistic lock conflict: version mismatch (ZN-ADR-004)")
	// ErrICCIDAlreadyRegistered: a SIM record already holds this ICCID. One
	// physical SIM is held by one record, of one tenant and brand (migration
	// 000011); which one is not disclosed.
	ErrICCIDAlreadyRegistered = errors.New("this ICCID is already registered")
)

// SIM / eSIM lifecycle — matches statemachine.SIM and DB CHECK constraint.
const (
	StatusInventory  = "INVENTORY"  // SIM received, not yet assigned
	StatusAssigned   = "ASSIGNED"   // assigned to a subscriber
	StatusActivated  = "ACTIVATED"  // live on network
	StatusSuspended  = "SUSPENDED"  // temporarily suspended
	StatusTerminated = "TERMINATED" // permanently deactivated
	StatusReplaced   = "REPLACED"   // replaced by another SIM
)

const (
	TypePhysical = "PHYSICAL"
	TypeESIM     = "ESIM"
)

// legalSIMTransitions is the canonical SIM state machine table.
var legalSIMTransitions = map[string][]string{
	StatusInventory:  {StatusAssigned, StatusTerminated},
	StatusAssigned:   {StatusActivated, StatusTerminated, StatusReplaced},
	StatusActivated:  {StatusSuspended, StatusTerminated, StatusReplaced},
	StatusSuspended:  {StatusActivated, StatusTerminated, StatusReplaced},
	StatusTerminated: {},
	StatusReplaced:   {},
}

// SIMRecord is the inventory and lifecycle record for a SIM or eSIM.
// It is owned by this service; other domains reference the network identity strings,
// never this table directly.
//
// TENANCY (ZN-ADR-007): TenantID, BrandID, DataResidencyRegion mandatory.
type SIMRecord struct {
	SIMID                string
	TenantID             string
	BrandID              string
	ICCID                string
	EID                  string // eSIM EID — empty for physical SIMs
	IMSI                 string
	MSISDN               string
	SIMType              string
	Status               string
	AssignedCustomerID   string
	AssignedAccountID    string
	AssignedSubscriberID string
	ProvisioningID       string
	OrderID              string
	JurisdictionCode     string

	// Mandatory baseline fields (Appendix A / ZN-ADR-007)
	DataResidencyRegion string
	Version             int
	SourceSystem        string
	CausationID         string
	CreatedBy           string
	UpdatedBy           string

	// Tracing
	CorrelationID string
	TraceID       string
	EvidenceID    string

	CreatedAt time.Time
	UpdatedAt time.Time
}

// SIMEvent is the domain event payload (ADR-010 naming).
type SIMEvent struct {
	SIMID               string    `json:"sim_id"`
	TenantID            string    `json:"tenant_id"`
	BrandID             string    `json:"brand_id"`
	ICCID               string    `json:"iccid"`
	MSISDN              string    `json:"msisdn,omitempty"`
	SIMType             string    `json:"sim_type"`
	Status              string    `json:"status"`
	EventType           string    `json:"event_type"`
	DataResidencyRegion string    `json:"data_residency_region"`
	JurisdictionCode    string    `json:"jurisdiction_code,omitempty"`
	CausationID         string    `json:"causation_id,omitempty"`
	CorrelationID       string    `json:"correlation_id"`
	Reason              string    `json:"reason,omitempty"`
	Timestamp           time.Time `json:"timestamp"`
}

// Validate enforces mandatory invariants.
func (s *SIMRecord) Validate() error {
	if s.TenantID == "" {
		return ErrMissingTenantID
	}
	if s.ICCID == "" {
		return ErrMissingICCID
	}
	if s.DataResidencyRegion == "" {
		return errors.New("data_residency_region is required (ZN-ADR-007)")
	}
	return nil
}

func (s *SIMRecord) transition(to string) error {
	targets, ok := legalSIMTransitions[s.Status]
	if !ok {
		return fmt.Errorf("%w: unknown state %q", ErrInvalidLifecycleTransition, s.Status)
	}
	for _, t := range targets {
		if t == to {
			s.Status = to
			s.Version++
			s.UpdatedAt = time.Now().UTC()
			return nil
		}
	}
	return fmt.Errorf("%w: %q → %q not permitted", ErrInvalidLifecycleTransition, s.Status, to)
}

func (s *SIMRecord) event(eventType, reason string) *SIMEvent {
	return &SIMEvent{
		SIMID:               s.SIMID,
		TenantID:            s.TenantID,
		BrandID:             s.BrandID,
		ICCID:               s.ICCID,
		MSISDN:              s.MSISDN,
		SIMType:             s.SIMType,
		Status:              s.Status,
		EventType:           eventType,
		DataResidencyRegion: s.DataResidencyRegion,
		JurisdictionCode:    s.JurisdictionCode,
		CausationID:         s.CausationID,
		CorrelationID:       s.CorrelationID,
		Reason:              reason,
		Timestamp:           s.UpdatedAt,
	}
}

// AddToInventory initialises a new SIMRecord in INVENTORY state.
func (s *SIMRecord) AddToInventory(
	id, tenantID, brandID, iccid, eid, imsi, msisdn, simType,
	jurisdictionCode, dataResidencyRegion,
	causationID, correlationID, traceID, sourceSystem, createdBy string,
) (*SIMEvent, error) {
	s.SIMID = id
	s.TenantID = tenantID
	s.BrandID = brandID
	s.ICCID = iccid
	s.EID = eid
	s.IMSI = imsi
	s.MSISDN = msisdn
	s.SIMType = simType
	s.Status = StatusInventory
	s.JurisdictionCode = jurisdictionCode
	s.DataResidencyRegion = dataResidencyRegion
	s.Version = 1
	s.SourceSystem = sourceSystem
	s.CausationID = causationID
	s.CorrelationID = correlationID
	s.TraceID = traceID
	s.CreatedBy = createdBy
	s.UpdatedBy = createdBy
	s.CreatedAt = time.Now().UTC()
	s.UpdatedAt = time.Now().UTC()

	if err := s.Validate(); err != nil {
		return nil, err
	}
	return s.event("sim.record.added_to_inventory.v1", ""), nil
}

// Assign transitions INVENTORY → ASSIGNED.
func (s *SIMRecord) Assign(customerID, accountID, subscriberID, orderID, causationID, updatedBy string) (*SIMEvent, error) {
	s.AssignedCustomerID = customerID
	s.AssignedAccountID = accountID
	s.AssignedSubscriberID = subscriberID
	s.OrderID = orderID
	s.CausationID = causationID
	s.UpdatedBy = updatedBy
	if err := s.transition(StatusAssigned); err != nil {
		return nil, err
	}
	return s.event("sim.record.assigned.v1", ""), nil
}

// Activate transitions ASSIGNED → ACTIVATED.
func (s *SIMRecord) Activate(msisdn, causationID, evidenceID, updatedBy string) (*SIMEvent, error) {
	if msisdn != "" {
		s.MSISDN = msisdn
	}
	s.CausationID = causationID
	s.EvidenceID = evidenceID
	s.UpdatedBy = updatedBy
	if err := s.transition(StatusActivated); err != nil {
		return nil, err
	}
	return s.event("sim.record.activated.v1", ""), nil
}

// ChangeNumber gives a SIM in service another number; its status stays.
func (s *SIMRecord) ChangeNumber(msisdn, causationID, evidenceID, updatedBy string) (*SIMEvent, error) {
	if msisdn == "" || (s.Status != StatusActivated && s.Status != StatusSuspended) {
		return nil, fmt.Errorf("%w: only a SIM in service gets another number", ErrInvalidLifecycleTransition)
	}
	s.MSISDN, s.CausationID, s.EvidenceID, s.UpdatedBy = msisdn, causationID, evidenceID, updatedBy
	s.Version++
	s.UpdatedAt = time.Now().UTC()
	return s.event("sim.record.number_changed.v1", ""), nil
}

// Suspend transitions ACTIVATED → SUSPENDED.
func (s *SIMRecord) Suspend(reason, causationID, updatedBy string) (*SIMEvent, error) {
	s.CausationID = causationID
	s.UpdatedBy = updatedBy
	if err := s.transition(StatusSuspended); err != nil {
		return nil, err
	}
	return s.event("sim.record.suspended.v1", reason), nil
}

// Reactivate transitions SUSPENDED → ACTIVATED.
func (s *SIMRecord) Reactivate(causationID, updatedBy string) (*SIMEvent, error) {
	s.CausationID = causationID
	s.UpdatedBy = updatedBy
	if err := s.transition(StatusActivated); err != nil {
		return nil, err
	}
	return s.event("sim.record.reactivated.v1", ""), nil
}

// Terminate transitions to TERMINATED.
func (s *SIMRecord) Terminate(reason, causationID, evidenceID, updatedBy string) (*SIMEvent, error) {
	s.CausationID = causationID
	s.EvidenceID = evidenceID
	s.UpdatedBy = updatedBy
	if err := s.transition(StatusTerminated); err != nil {
		return nil, err
	}
	return s.event("sim.record.terminated.v1", reason), nil
}

// Replace transitions to REPLACED.
func (s *SIMRecord) Replace(reason, causationID, evidenceID, updatedBy string) (*SIMEvent, error) {
	s.CausationID = causationID
	s.EvidenceID = evidenceID
	s.UpdatedBy = updatedBy
	if err := s.transition(StatusReplaced); err != nil {
		return nil, err
	}
	return s.event("sim.record.replaced.v1", reason), nil
}
