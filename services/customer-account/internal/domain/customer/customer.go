package customer

import (
	"errors"
	"time"
)

var (
	ErrInvalidLifecycleTransition = errors.New("invalid customer lifecycle state transition")
	ErrInvalidCustomerType        = errors.New("invalid customer type")
	ErrMissingPartyID             = errors.New("party ID is required")
	ErrMissingTenantID            = errors.New("tenant ID is required")
)

// Lifecycle states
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
	TraceID         string
	CorrelationID   string
	EvidenceID      string
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

type CustomerEvent struct {
	CustomerID string    `json:"customer_id"`
	PartyID    string    `json:"party_id"`
	TenantID   string    `json:"tenant_id"`
	BrandID    string    `json:"brand_id"`
	EventType  string    `json:"event_type"`
	Reason     string    `json:"reason,omitempty"`
	Timestamp  time.Time `json:"timestamp"`
}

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
	return nil
}

func (c *Customer) Create(id, partyID, tenantID, brandID, customerType, segment string, traceID, correlationID string) (*CustomerEvent, error) {
	c.CustomerID = id
	c.PartyID = partyID
	c.TenantID = tenantID
	c.BrandID = brandID
	c.CustomerType = customerType
	c.Segment = segment
	c.RiskLevel = "STANDARD"
	c.LifecycleStatus = StatusDraft
	c.KYCStatus = KYCPending
	c.TraceID = traceID
	c.CorrelationID = correlationID
	c.CreatedAt = time.Now().UTC()
	c.UpdatedAt = time.Now().UTC()

	if err := c.Validate(); err != nil {
		return nil, err
	}

	return &CustomerEvent{
		CustomerID: c.CustomerID,
		PartyID:    c.PartyID,
		TenantID:   c.TenantID,
		BrandID:    c.BrandID,
		EventType:  "CustomerCreated",
		Timestamp:  c.CreatedAt,
	}, nil
}

func (c *Customer) SubmitForKYC() (*CustomerEvent, error) {
	if c.LifecycleStatus != StatusDraft {
		return nil, ErrInvalidLifecycleTransition
	}
	c.LifecycleStatus = StatusPendingKYC
	c.KYCStatus = KYCInProgress
	c.UpdatedAt = time.Now().UTC()
	return &CustomerEvent{CustomerID: c.CustomerID, PartyID: c.PartyID, TenantID: c.TenantID, BrandID: c.BrandID, EventType: "CustomerUpdated", Timestamp: c.UpdatedAt}, nil
}

func (c *Customer) Activate() (*CustomerEvent, error) {
	if c.LifecycleStatus != StatusPendingKYC {
		return nil, ErrInvalidLifecycleTransition
	}
	c.LifecycleStatus = StatusActive
	c.KYCStatus = KYCApproved
	c.UpdatedAt = time.Now().UTC()
	return &CustomerEvent{CustomerID: c.CustomerID, PartyID: c.PartyID, TenantID: c.TenantID, BrandID: c.BrandID, EventType: "CustomerActivated", Timestamp: c.UpdatedAt}, nil
}

func (c *Customer) Suspend(reason string) (*CustomerEvent, error) {
	if c.LifecycleStatus != StatusActive {
		return nil, ErrInvalidLifecycleTransition
	}
	c.LifecycleStatus = StatusSuspended
	c.UpdatedAt = time.Now().UTC()
	return &CustomerEvent{CustomerID: c.CustomerID, PartyID: c.PartyID, TenantID: c.TenantID, BrandID: c.BrandID, EventType: "CustomerSuspended", Reason: reason, Timestamp: c.UpdatedAt}, nil
}

func (c *Customer) Terminate(reason string) (*CustomerEvent, error) {
	if c.LifecycleStatus != StatusSuspended && c.LifecycleStatus != StatusActive {
		return nil, ErrInvalidLifecycleTransition
	}
	c.LifecycleStatus = StatusTerminated
	c.UpdatedAt = time.Now().UTC()
	return &CustomerEvent{CustomerID: c.CustomerID, PartyID: c.PartyID, TenantID: c.TenantID, BrandID: c.BrandID, EventType: "CustomerTerminated", Reason: reason, Timestamp: c.UpdatedAt}, nil
}
