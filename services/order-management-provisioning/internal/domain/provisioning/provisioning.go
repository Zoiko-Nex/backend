package provisioning

import (
	"errors"
	"fmt"
	"regexp"
	"time"
)

var (
	ErrInvalidLifecycleTransition = errors.New("invalid provisioning state transition")
	ErrMissingOrderID             = errors.New("order ID is required")
	ErrMissingTenantID            = errors.New("tenant ID is required")
	ErrVersionConflict            = errors.New("optimistic lock conflict: version mismatch (ZN-ADR-004)")
	// ErrInvalidFulfilmentRoute is returned for a route other than API or MANUAL.
	ErrInvalidFulfilmentRoute = errors.New("fulfilment_route must be API or MANUAL")
	// ErrInvalidSupplierCode is returned for a malformed supplier code, or a
	// MANUAL route that names no supplier.
	ErrInvalidSupplierCode = errors.New("supplier_code must be 2-64 characters of A-Z, 0-9 and _, starting with a letter; MANUAL fulfilment requires one")
	// ErrRouteFixed is returned when the route is changed after provisioning has
	// left PENDING. The route decides who may complete the work, so changing it
	// mid-flight would hand a supplier's task to a different path silently.
	ErrRouteFixed = errors.New("fulfilment_route cannot change once provisioning has started")
	// ErrDuplicateProvisioning is returned when a policy-routed product of an
	// order already has a provisioning record that has not FAILED (issue #70).
	ErrDuplicateProvisioning = errors.New("this product of the order already has a provisioning record")
)

// Fulfilment routes. API is the default and the only behaviour that existed
// before manual fulfilment: the record is driven by its caller (or a provider
// adapter) through the generic transitions. MANUAL records are fulfilled by an
// operator through the manual fulfilment queue, and the generic activation
// path refuses them.
const (
	RouteAPI    = "API"
	RouteManual = "MANUAL"
)

var supplierCodePattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]{1,63}$`)

// Provisioning lifecycle — matches statemachine.Provisioning and DB CHECK constraint.
const (
	StatusPending     = "PENDING"
	StatusInProgress  = "IN_PROGRESS"
	StatusActivated   = "ACTIVATED"
	StatusSuspended   = "SUSPENDED"
	StatusDeactivated = "DEACTIVATED"
	StatusFailed      = "FAILED"
)

// SIM/eSIM lifecycle — matches statemachine.SIM
const (
	SIMStatusInventory  = "INVENTORY"
	SIMStatusAssigned   = "ASSIGNED"
	SIMStatusActivated  = "ACTIVATED"
	SIMStatusSuspended  = "SUSPENDED"
	SIMStatusReplaced   = "REPLACED"
	SIMStatusTerminated = "TERMINATED"
)

// legalProvisioningTransitions is the canonical provisioning state machine table.
var legalProvisioningTransitions = map[string][]string{
	StatusPending:     {StatusInProgress, StatusFailed},
	StatusInProgress:  {StatusActivated, StatusFailed},
	StatusActivated:   {StatusSuspended, StatusDeactivated},
	StatusSuspended:   {StatusActivated, StatusDeactivated},
	StatusDeactivated: {},
	StatusFailed:      {},
}

// ProvisioningRecord owns the network-side provisioning state.
// Separate from Order: Order tracks commercial state; Provisioning tracks network/SIM/eSIM.
//
// SAGA PATTERN (P1-5): Fail() is the compensating action for a failed saga step.
// Every transition emits a ProvisioningEvent consumed by the Temporal OrderSaga.
//
// TENANCY (ZN-ADR-007): TenantID, BrandID, DataResidencyRegion mandatory.
type ProvisioningRecord struct {
	ProvisioningID   string
	OrderID          string
	TenantID         string
	BrandID          string
	CustomerID       string
	AccountID        string
	SubscriberID     string
	ProductID        string
	NetworkIdentity  string // MSISDN / IMSI / ICCID / eSIM EID — assigned by network
	ServiceType      string
	Status           string
	FailureReason    string
	ProviderRef      string
	JurisdictionCode string

	// FulfilmentRoute is RouteAPI or RouteManual. It is chosen explicitly when
	// the record is created and is never inferred from provider behaviour.
	FulfilmentRoute string
	// SupplierCode names the supplier that fulfils the record (e.g. BT_OPS).
	// Required for RouteManual, optional for RouteAPI.
	SupplierCode string
	// RoutingPolicyID is the product fulfilment route the record was created
	// under (issue #70). Empty for brands not enrolled in product routing. Set
	// once at creation; a record with a policy is never activated through the
	// generic ACTIVATE path.
	RoutingPolicyID string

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

// ProvisioningEvent is the domain event payload (ADR-010 naming).
type ProvisioningEvent struct {
	ProvisioningID      string    `json:"provisioning_id"`
	OrderID             string    `json:"order_id"`
	TenantID            string    `json:"tenant_id"`
	BrandID             string    `json:"brand_id"`
	CustomerID          string    `json:"customer_id"`
	ServiceType         string    `json:"service_type"`
	NetworkIdentity     string    `json:"network_identity,omitempty"`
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
func (p *ProvisioningRecord) Validate() error {
	if p.TenantID == "" {
		return ErrMissingTenantID
	}
	if p.OrderID == "" {
		return ErrMissingOrderID
	}
	if p.DataResidencyRegion == "" {
		return errors.New("data_residency_region is required (ZN-ADR-007)")
	}
	return nil
}

func (p *ProvisioningRecord) transition(to string) error {
	targets, ok := legalProvisioningTransitions[p.Status]
	if !ok {
		return fmt.Errorf("%w: unknown state %q", ErrInvalidLifecycleTransition, p.Status)
	}
	for _, t := range targets {
		if t == to {
			p.Status = to
			p.Version++
			p.UpdatedAt = time.Now().UTC()
			return nil
		}
	}
	return fmt.Errorf("%w: %q → %q not permitted", ErrInvalidLifecycleTransition, p.Status, to)
}

func (p *ProvisioningRecord) event(eventType, reason string) *ProvisioningEvent {
	return &ProvisioningEvent{
		ProvisioningID:      p.ProvisioningID,
		OrderID:             p.OrderID,
		TenantID:            p.TenantID,
		BrandID:             p.BrandID,
		CustomerID:          p.CustomerID,
		ServiceType:         p.ServiceType,
		NetworkIdentity:     p.NetworkIdentity,
		Status:              p.Status,
		EventType:           eventType,
		DataResidencyRegion: p.DataResidencyRegion,
		JurisdictionCode:    p.JurisdictionCode,
		CausationID:         p.CausationID,
		CorrelationID:       p.CorrelationID,
		Reason:              reason,
		Timestamp:           p.UpdatedAt,
	}
}

// Create initialises a new ProvisioningRecord in PENDING state.
func (p *ProvisioningRecord) Create(
	id, orderID, tenantID, brandID, customerID, accountID, subscriberID,
	productID, networkIdentity, serviceType, jurisdictionCode, dataResidencyRegion,
	causationID, correlationID, traceID, sourceSystem, createdBy string,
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
	p.FulfilmentRoute = RouteAPI
	p.JurisdictionCode = jurisdictionCode
	p.DataResidencyRegion = dataResidencyRegion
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

	return p.event("provisioning.record.created.v1", ""), nil
}

// SetFulfilmentRoute selects how the record will be fulfilled. It is allowed
// only while the record is PENDING; after that the route is fixed. An empty
// route means API, so callers that never mention a route keep today's
// behaviour exactly.
func (p *ProvisioningRecord) SetFulfilmentRoute(route, supplierCode string) error {
	if p.Status != StatusPending {
		return ErrRouteFixed
	}
	if route == "" {
		route = RouteAPI
	}
	if route != RouteAPI && route != RouteManual {
		return ErrInvalidFulfilmentRoute
	}
	if supplierCode != "" && !supplierCodePattern.MatchString(supplierCode) {
		return ErrInvalidSupplierCode
	}
	if route == RouteManual && supplierCode == "" {
		return ErrInvalidSupplierCode
	}
	p.FulfilmentRoute = route
	p.SupplierCode = supplierCode
	return nil
}

// IsManual reports whether the record is fulfilled through the manual queue.
func (p *ProvisioningRecord) IsManual() bool { return p.FulfilmentRoute == RouteManual }

// IsPolicyRouted reports whether the record's route came from the product
// fulfilment routing policy rather than from the caller.
func (p *ProvisioningRecord) IsPolicyRouted() bool { return p.RoutingPolicyID != "" }

// ValidSupplierCode reports whether code is a well-formed supplier code.
func ValidSupplierCode(code string) bool { return supplierCodePattern.MatchString(code) }

// Start transitions PENDING → IN_PROGRESS.
func (p *ProvisioningRecord) Start(causationID, updatedBy string) (*ProvisioningEvent, error) {
	p.CausationID = causationID
	p.UpdatedBy = updatedBy
	if err := p.transition(StatusInProgress); err != nil {
		return nil, err
	}
	return p.event("provisioning.record.started.v1", ""), nil
}

// Activate transitions IN_PROGRESS → ACTIVATED. Sets the provider reference and final network identity.
func (p *ProvisioningRecord) Activate(providerRef, networkIdentity, causationID, evidenceID, updatedBy string) (*ProvisioningEvent, error) {
	p.ProviderRef = providerRef
	if networkIdentity != "" {
		p.NetworkIdentity = networkIdentity
	}
	p.CausationID = causationID
	p.EvidenceID = evidenceID
	p.UpdatedBy = updatedBy
	if err := p.transition(StatusActivated); err != nil {
		return nil, err
	}
	return p.event("provisioning.record.activated.v1", ""), nil
}

// Suspend transitions ACTIVATED → SUSPENDED.
func (p *ProvisioningRecord) Suspend(reason, causationID, updatedBy string) (*ProvisioningEvent, error) {
	p.CausationID = causationID
	p.UpdatedBy = updatedBy
	if err := p.transition(StatusSuspended); err != nil {
		return nil, err
	}
	return p.event("provisioning.record.suspended.v1", reason), nil
}

// Reactivate transitions SUSPENDED → ACTIVATED.
func (p *ProvisioningRecord) Reactivate(causationID, updatedBy string) (*ProvisioningEvent, error) {
	p.CausationID = causationID
	p.UpdatedBy = updatedBy
	if err := p.transition(StatusActivated); err != nil {
		return nil, err
	}
	return p.event("provisioning.record.reactivated.v1", ""), nil
}

// Deactivate transitions to DEACTIVATED (terminal).
func (p *ProvisioningRecord) Deactivate(reason, causationID, evidenceID, updatedBy string) (*ProvisioningEvent, error) {
	p.CausationID = causationID
	p.EvidenceID = evidenceID
	p.UpdatedBy = updatedBy
	if err := p.transition(StatusDeactivated); err != nil {
		return nil, err
	}
	return p.event("provisioning.record.deactivated.v1", reason), nil
}

// Fail is the saga compensating action for a failed provisioning step.
func (p *ProvisioningRecord) Fail(reason, causationID, updatedBy string) (*ProvisioningEvent, error) {
	p.FailureReason = reason
	p.CausationID = causationID
	p.UpdatedBy = updatedBy
	if err := p.transition(StatusFailed); err != nil {
		return nil, err
	}
	return p.event("provisioning.record.failed.v1", reason), nil
}
