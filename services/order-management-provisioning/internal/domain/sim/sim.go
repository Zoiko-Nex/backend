package sim

import (
	"errors"
	"time"
)

var (
	ErrInvalidLifecycleTransition = errors.New("invalid SIM lifecycle state transition")
	ErrMissingTenantID            = errors.New("tenant ID is required")
	ErrMissingICCID               = errors.New("ICCID is required")
)

// SIM / eSIM lifecycle — state-machine controlled per P1-3 and §19.
// Profile states must be state-machine controlled and evidenced.
const (
	StatusInventory   = "INVENTORY"   // SIM received, not yet assigned
	StatusAssigned    = "ASSIGNED"    // assigned to a subscriber
	StatusActivated   = "ACTIVATED"   // live on network
	StatusSuspended   = "SUSPENDED"   // temporarily suspended
	StatusTerminated  = "TERMINATED"  // permanently deactivated
	StatusReplaced    = "REPLACED"    // replaced by another SIM
)

const (
	TypePhysical = "PHYSICAL"
	TypeESIM     = "ESIM"
)

// SIMRecord is the inventory and lifecycle record for a SIM or eSIM.
// It is owned by this service; other domains reference the network identity strings,
// never this table directly.
type SIMRecord struct {
	SIMID            string
	TenantID         string
	BrandID          string
	ICCID            string
	EID              string // eSIM EID — empty for physical SIMs
	IMSI             string
	MSISDN           string
	SIMType          string
	Status           string
	AssignedCustomerID string
	AssignedAccountID  string
	AssignedSubscriberID string
	ProvisioningID   string
	OrderID          string
	JurisdictionCode string
	CorrelationID    string
	TraceID          string
	EvidenceID       string
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

type SIMEvent struct {
	SIMID          string    `json:"sim_id"`
	TenantID       string    `json:"tenant_id"`
	ICCID          string    `json:"iccid"`
	MSISDN         string    `json:"msisdn,omitempty"`
	SIMType        string    `json:"sim_type"`
	EventType      string    `json:"event_type"`
	Reason         string    `json:"reason,omitempty"`
	CorrelationID  string    `json:"correlation_id"`
	Timestamp      time.Time `json:"timestamp"`
}

func (s *SIMRecord) Validate() error {
	if s.TenantID == "" {
		return ErrMissingTenantID
	}
	if s.ICCID == "" {
		return ErrMissingICCID
	}
	return nil
}

func (s *SIMRecord) AddToInventory(
	id, tenantID, brandID, iccid, eid, imsi, msisdn, simType,
	jurisdictionCode, correlationID, traceID string,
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
	s.CorrelationID = correlationID
	s.TraceID = traceID
	s.CreatedAt = time.Now().UTC()
	s.UpdatedAt = time.Now().UTC()

	if err := s.Validate(); err != nil {
		return nil, err
	}
	return s.event("SIMAddedToInventory"), nil
}

func (s *SIMRecord) Assign(customerID, accountID, subscriberID, orderID string) (*SIMEvent, error) {
	if s.Status != StatusInventory {
		return nil, ErrInvalidLifecycleTransition
	}
	s.Status = StatusAssigned
	s.AssignedCustomerID = customerID
	s.AssignedAccountID = accountID
	s.AssignedSubscriberID = subscriberID
	s.OrderID = orderID
	s.UpdatedAt = time.Now().UTC()
	return s.event("SIMAssigned"), nil
}

func (s *SIMRecord) Activate(msisdn string) (*SIMEvent, error) {
	if s.Status != StatusAssigned {
		return nil, ErrInvalidLifecycleTransition
	}
	if msisdn != "" {
		s.MSISDN = msisdn
	}
	s.Status = StatusActivated
	s.UpdatedAt = time.Now().UTC()
	ev := s.event("SIMActivated")
	ev.MSISDN = s.MSISDN
	return ev, nil
}

func (s *SIMRecord) Suspend(reason string) (*SIMEvent, error) {
	if s.Status != StatusActivated {
		return nil, ErrInvalidLifecycleTransition
	}
	s.Status = StatusSuspended
	s.UpdatedAt = time.Now().UTC()
	ev := s.event("SIMSuspended")
	ev.Reason = reason
	return ev, nil
}

func (s *SIMRecord) Reactivate() (*SIMEvent, error) {
	if s.Status != StatusSuspended {
		return nil, ErrInvalidLifecycleTransition
	}
	s.Status = StatusActivated
	s.UpdatedAt = time.Now().UTC()
	return s.event("SIMReactivated"), nil
}

func (s *SIMRecord) Terminate(reason string) (*SIMEvent, error) {
	if s.Status != StatusActivated && s.Status != StatusSuspended {
		return nil, ErrInvalidLifecycleTransition
	}
	s.Status = StatusTerminated
	s.UpdatedAt = time.Now().UTC()
	ev := s.event("SIMTerminated")
	ev.Reason = reason
	return ev, nil
}

func (s *SIMRecord) Replace(reason string) (*SIMEvent, error) {
	if s.Status != StatusActivated && s.Status != StatusSuspended {
		return nil, ErrInvalidLifecycleTransition
	}
	s.Status = StatusReplaced
	s.UpdatedAt = time.Now().UTC()
	ev := s.event("SIMReplaced")
	ev.Reason = reason
	return ev, nil
}

func (s *SIMRecord) event(eventType string) *SIMEvent {
	return &SIMEvent{
		SIMID: s.SIMID, TenantID: s.TenantID, ICCID: s.ICCID,
		MSISDN: s.MSISDN, SIMType: s.SIMType,
		EventType: eventType, CorrelationID: s.CorrelationID, Timestamp: s.UpdatedAt,
	}
}
