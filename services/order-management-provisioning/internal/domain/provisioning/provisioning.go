package provisioning

import (
	"errors"
	"time"
)

var (
	ErrInvalidLifecycleTransition = errors.New("invalid provisioning state transition")
	ErrMissingOrderID             = errors.New("order ID is required")
	ErrMissingTenantID            = errors.New("tenant ID is required")
)

// Provisioning lifecycle — state-machine controlled per P1-3.
// A ProvisioningRecord tracks the fulfilment execution for one Order.
// Uses saga compensation: every step can be rolled back.
const (
	StatusPending     = "PENDING"
	StatusInProgress  = "IN_PROGRESS"
	StatusActivated   = "ACTIVATED"
	StatusSuspended   = "SUSPENDED"
	StatusDeactivated = "DEACTIVATED"
	StatusFailed      = "FAILED"
)

// ProvisioningRecord owns the network-side provisioning state.
// It is separate from the Order so Order can track commercial state
// while Provisioning tracks network/SIM/eSIM fulfilment state independently.
type ProvisioningRecord struct {
	ProvisioningID   string
	OrderID          string
	TenantID         string
	BrandID          string
	CustomerID       string
	AccountID        string
	SubscriberID     string
	ProductID        string
	// MSISDN / IMSI / SIM ICCID / eSIM EID — the network identity assigned
	NetworkIdentity  string
	ServiceType      string
	Status           string
	FailureReason    string
	ProviderRef      string
	JurisdictionCode string
	CorrelationID    string
	TraceID          string
	EvidenceID       string
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

type ProvisioningEvent struct {
	ProvisioningID string    `json:"provisioning_id"`
	OrderID        string    `json:"order_id"`
	TenantID       string    `json:"tenant_id"`
	CustomerID     string    `json:"customer_id"`
	ServiceType    string    `json:"service_type"`
	NetworkIdentity string   `json:"network_identity,omitempty"`
	EventType      string    `json:"event_type"`
	Reason         string    `json:"reason,omitempty"`
	CorrelationID  string    `json:"correlation_id"`
	Timestamp      time.Time `json:"timestamp"`
}

func (p *ProvisioningRecord) Validate() error {
	if p.TenantID == "" {
		return ErrMissingTenantID
	}
	if p.OrderID == "" {
		return ErrMissingOrderID
	}
	return nil
}

func (p *ProvisioningRecord) Create(
	id, orderID, tenantID, brandID, customerID, accountID, subscriberID,
	productID, networkIdentity, serviceType, jurisdictionCode,
	correlationID, traceID string,
) (*ProvisioningEvent, error) {
	p.ProvisioningID = id
	p.OrderID = orderID
	p.TenantID = tenantID
	p.BrandID = brandID
	p.CustomerID = customerID
	p.AccountID = accountID
	p.SubscriberID = subscriberID
	p.ProductID = productID
	p.NetworkIdentity = networkIdentity
	p.ServiceType = serviceType
	p.Status = StatusPending
	p.JurisdictionCode = jurisdictionCode
	p.CorrelationID = correlationID
	p.TraceID = traceID
	p.CreatedAt = time.Now().UTC()
	p.UpdatedAt = time.Now().UTC()

	if err := p.Validate(); err != nil {
		return nil, err
	}

	return p.event("ProvisioningCreated"), nil
}

func (p *ProvisioningRecord) Start() (*ProvisioningEvent, error) {
	if p.Status != StatusPending {
		return nil, ErrInvalidLifecycleTransition
	}
	p.Status = StatusInProgress
	p.UpdatedAt = time.Now().UTC()
	return p.event("ProvisioningStarted"), nil
}

func (p *ProvisioningRecord) Activate(providerRef, networkIdentity string) (*ProvisioningEvent, error) {
	if p.Status != StatusInProgress {
		return nil, ErrInvalidLifecycleTransition
	}
	p.Status = StatusActivated
	p.ProviderRef = providerRef
	if networkIdentity != "" {
		p.NetworkIdentity = networkIdentity
	}
	p.UpdatedAt = time.Now().UTC()
	ev := p.event("ProvisioningActivated")
	ev.NetworkIdentity = p.NetworkIdentity
	return ev, nil
}

func (p *ProvisioningRecord) Suspend(reason string) (*ProvisioningEvent, error) {
	if p.Status != StatusActivated {
		return nil, ErrInvalidLifecycleTransition
	}
	p.Status = StatusSuspended
	p.UpdatedAt = time.Now().UTC()
	ev := p.event("ProvisioningSuspended")
	ev.Reason = reason
	return ev, nil
}

func (p *ProvisioningRecord) Reactivate() (*ProvisioningEvent, error) {
	if p.Status != StatusSuspended {
		return nil, ErrInvalidLifecycleTransition
	}
	p.Status = StatusActivated
	p.UpdatedAt = time.Now().UTC()
	return p.event("ProvisioningReactivated"), nil
}

func (p *ProvisioningRecord) Deactivate(reason string) (*ProvisioningEvent, error) {
	if p.Status != StatusActivated && p.Status != StatusSuspended {
		return nil, ErrInvalidLifecycleTransition
	}
	p.Status = StatusDeactivated
	p.UpdatedAt = time.Now().UTC()
	ev := p.event("ProvisioningDeactivated")
	ev.Reason = reason
	return ev, nil
}

// Fail is the compensating action — rolls back a failed provisioning saga step.
func (p *ProvisioningRecord) Fail(reason string) (*ProvisioningEvent, error) {
	if p.Status == StatusActivated || p.Status == StatusDeactivated {
		return nil, ErrInvalidLifecycleTransition
	}
	p.Status = StatusFailed
	p.FailureReason = reason
	p.UpdatedAt = time.Now().UTC()
	ev := p.event("ProvisioningFailed")
	ev.Reason = reason
	return ev, nil
}

func (p *ProvisioningRecord) event(eventType string) *ProvisioningEvent {
	return &ProvisioningEvent{
		ProvisioningID:  p.ProvisioningID,
		OrderID:         p.OrderID,
		TenantID:        p.TenantID,
		CustomerID:      p.CustomerID,
		ServiceType:     p.ServiceType,
		NetworkIdentity: p.NetworkIdentity,
		EventType:       eventType,
		CorrelationID:   p.CorrelationID,
		Timestamp:       p.UpdatedAt,
	}
}
