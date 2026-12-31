package order

import (
	"errors"
	"fmt"
	"time"
)

var (
	ErrInvalidLifecycleTransition = errors.New("invalid order lifecycle state transition")
	ErrInvalidOrderType           = errors.New("invalid order type")
	ErrMissingTenantID            = errors.New("tenant ID is required")
	ErrMissingCustomerID          = errors.New("customer ID is required")
	ErrMissingAccountID           = errors.New("account ID is required")
	ErrMissingCatalogVersion      = errors.New("catalog_version_id is required: without it there is no record of which catalog version priced the order")
	ErrVersionConflict            = errors.New("optimistic lock conflict: version mismatch (ZN-ADR-004)")
)

// Order lifecycle — matches statemachine.Order and ordering.orders CHECK constraint.
const (
	StatusPending      = "PENDING"
	StatusValidating   = "VALIDATING"
	StatusConfirmed    = "CONFIRMED"
	StatusProvisioning = "PROVISIONING"
	StatusActive       = "ACTIVE"
	StatusFailed       = "FAILED"
	StatusCancelled    = "CANCELLED"
	StatusCompleted    = "COMPLETED"
)

const (
	TypeNewService     = "NEW_SERVICE"
	TypeAddOn          = "ADD_ON"
	TypeUpgrade        = "UPGRADE"
	TypeDowngrade      = "DOWNGRADE"
	TypeCancellation   = "CANCELLATION"
	TypePortIn         = "PORT_IN"
	TypePortOut        = "PORT_OUT"
	TypeSIMReplacement = "SIM_REPLACEMENT"
	TypeESIMActivation = "ESIM_ACTIVATION"
	TypeRenewal        = "RENEWAL"
)

// Sells reports whether the order type sells something new. The others change,
// replace, renew or end what the customer already has.
func Sells(orderType string) bool {
	switch orderType {
	case TypeNewService, TypeAddOn, TypeUpgrade, TypePortIn, TypeESIMActivation:
		return true
	}
	return false
}

var validOrderTypes = map[string]bool{
	TypeNewService: true, TypeAddOn: true, TypeUpgrade: true,
	TypeDowngrade: true, TypeCancellation: true, TypePortIn: true,
	TypePortOut: true, TypeSIMReplacement: true, TypeESIMActivation: true,
	TypeRenewal: true,
}

// legalTransitions is the canonical order state machine table (mirrors statemachine.Order).
// All lifecycle methods use this table — no ad-hoc conditional checks allowed.
var legalTransitions = map[string][]string{
	StatusPending:      {StatusValidating, StatusCancelled},
	StatusValidating:   {StatusConfirmed, StatusFailed},
	StatusConfirmed:    {StatusProvisioning, StatusCancelled},
	StatusProvisioning: {StatusActive, StatusFailed},
	StatusActive:       {StatusCompleted, StatusCancelled},
	StatusFailed:       {},
	StatusCancelled:    {},
	StatusCompleted:    {},
}

// Order is the aggregate root for an order lifecycle.
//
// SAGA PATTERN (P1-5): Every state transition emits an OrderEvent that drives
// the Temporal OrderSaga. Compensating transitions (Fail, Cancel) are
// saga-compensation actions — they must emit events so the saga orchestrator
// can trigger rollback of downstream steps.
//
// TENANCY (ZN-ADR-007): TenantID, BrandID, DataResidencyRegion mandatory.
//
// STATE MACHINE: legalTransitions enforces allowed paths.
type Order struct {
	OrderID          string
	TenantID         string
	BrandID          string
	CustomerID       string
	AccountID        string
	SubscriberID     string
	OrderType        string
	Status           string
	CatalogVersionID string
	PolicyVersionID  string
	JurisdictionCode string
	CountryCode      string
	CurrencyCode     string
	FailureReason    string

	// Mandatory baseline fields (Appendix A / ZN-ADR-007)
	DataResidencyRegion string
	Version             int
	SourceSystem        string
	CausationID         string
	WorkflowID          string // Temporal workflow ID for this order's saga
	CreatedBy           string
	UpdatedBy           string

	// Tracing
	CorrelationID string
	TraceID       string
	EvidenceID    string

	CreatedAt time.Time
	UpdatedAt time.Time
}

// OrderEvent is the domain event payload (ADR-010 naming: domain.entity.action.v1).
type OrderEvent struct {
	OrderID             string    `json:"order_id"`
	TenantID            string    `json:"tenant_id"`
	BrandID             string    `json:"brand_id"`
	CustomerID          string    `json:"customer_id"`
	AccountID           string    `json:"account_id"`
	OrderType           string    `json:"order_type"`
	Status              string    `json:"status"`
	EventType           string    `json:"event_type"`
	DataResidencyRegion string    `json:"data_residency_region"`
	JurisdictionCode    string    `json:"jurisdiction_code,omitempty"`
	CausationID         string    `json:"causation_id,omitempty"`
	CorrelationID       string    `json:"correlation_id"`
	WorkflowID          string    `json:"workflow_id,omitempty"`
	Reason              string    `json:"reason,omitempty"`
	Timestamp           time.Time `json:"timestamp"`
}

// Validate enforces mandatory invariants.
func (o *Order) Validate() error {
	if o.TenantID == "" {
		return ErrMissingTenantID
	}
	if o.CustomerID == "" {
		return ErrMissingCustomerID
	}
	if o.AccountID == "" {
		return ErrMissingAccountID
	}
	if !validOrderTypes[o.OrderType] {
		return ErrInvalidOrderType
	}
	if o.DataResidencyRegion == "" {
		return errors.New("data_residency_region is required (ZN-ADR-007)")
	}
	// ordering.orders declares catalog_version_id NOT NULL, but an empty string
	// satisfies that constraint in Postgres, so the column was accepting values that
	// prove nothing. Without a catalog version there is no way to establish later
	// which catalog priced the order, which breaks the money trace from product rule
	// to evidence (CLAUDE.md §17).
	if o.CatalogVersionID == "" {
		return ErrMissingCatalogVersion
	}
	return nil
}

func (o *Order) transition(to string) error {
	targets, ok := legalTransitions[o.Status]
	if !ok {
		return fmt.Errorf("%w: unknown state %q", ErrInvalidLifecycleTransition, o.Status)
	}
	for _, t := range targets {
		if t == to {
			o.Status = to
			o.Version++
			o.UpdatedAt = time.Now().UTC()
			return nil
		}
	}
	return fmt.Errorf("%w: %q → %q not permitted", ErrInvalidLifecycleTransition, o.Status, to)
}

func (o *Order) event(eventType, reason string) *OrderEvent {
	return &OrderEvent{
		OrderID:             o.OrderID,
		TenantID:            o.TenantID,
		BrandID:             o.BrandID,
		CustomerID:          o.CustomerID,
		AccountID:           o.AccountID,
		OrderType:           o.OrderType,
		Status:              o.Status,
		EventType:           eventType,
		DataResidencyRegion: o.DataResidencyRegion,
		JurisdictionCode:    o.JurisdictionCode,
		CausationID:         o.CausationID,
		CorrelationID:       o.CorrelationID,
		WorkflowID:          o.WorkflowID,
		Reason:              reason,
		Timestamp:           o.UpdatedAt,
	}
}

// Create initialises a new Order in PENDING state.
func (o *Order) Create(
	id, tenantID, brandID, customerID, accountID, subscriberID,
	orderType, catalogVersionID, policyVersionID, jurisdictionCode,
	countryCode, currencyCode, dataResidencyRegion,
	workflowID, causationID, correlationID, traceID, sourceSystem, createdBy string,
) (*OrderEvent, error) {
	o.OrderID = id
	o.TenantID = tenantID
	o.BrandID = brandID
	o.CustomerID = customerID
	o.AccountID = accountID
	o.SubscriberID = subscriberID
	o.OrderType = orderType
	o.Status = StatusPending
	o.CatalogVersionID = catalogVersionID
	o.PolicyVersionID = policyVersionID
	o.JurisdictionCode = jurisdictionCode
	o.CountryCode = countryCode
	o.CurrencyCode = currencyCode
	o.DataResidencyRegion = dataResidencyRegion
	o.WorkflowID = workflowID
	o.Version = 1
	o.SourceSystem = sourceSystem
	o.CausationID = causationID
	o.CorrelationID = correlationID
	o.TraceID = traceID
	o.CreatedBy = createdBy
	o.UpdatedBy = createdBy
	o.CreatedAt = time.Now().UTC()
	o.UpdatedAt = time.Now().UTC()

	if err := o.Validate(); err != nil {
		return nil, err
	}

	return o.event("ordering.order.created.v1", ""), nil
}

// BeginValidation transitions PENDING → VALIDATING.
func (o *Order) BeginValidation(causationID, updatedBy string) (*OrderEvent, error) {
	o.CausationID = causationID
	o.UpdatedBy = updatedBy
	if err := o.transition(StatusValidating); err != nil {
		return nil, err
	}
	return o.event("ordering.order.validation_started.v1", ""), nil
}

// Confirm transitions VALIDATING → CONFIRMED.
func (o *Order) Confirm(causationID, updatedBy string) (*OrderEvent, error) {
	o.CausationID = causationID
	o.UpdatedBy = updatedBy
	if err := o.transition(StatusConfirmed); err != nil {
		return nil, err
	}
	return o.event("ordering.order.confirmed.v1", ""), nil
}

// StartProvisioning transitions CONFIRMED → PROVISIONING.
func (o *Order) StartProvisioning(causationID, updatedBy string) (*OrderEvent, error) {
	o.CausationID = causationID
	o.UpdatedBy = updatedBy
	if err := o.transition(StatusProvisioning); err != nil {
		return nil, err
	}
	return o.event("ordering.order.provisioning_started.v1", ""), nil
}

// Activate transitions PROVISIONING → ACTIVE.
func (o *Order) Activate(causationID, evidenceID, updatedBy string) (*OrderEvent, error) {
	o.CausationID = causationID
	o.EvidenceID = evidenceID
	o.UpdatedBy = updatedBy
	if err := o.transition(StatusActive); err != nil {
		return nil, err
	}
	return o.event("ordering.order.activated.v1", ""), nil
}

// Complete transitions ACTIVE → COMPLETED.
func (o *Order) Complete(causationID, evidenceID, updatedBy string) (*OrderEvent, error) {
	o.CausationID = causationID
	o.EvidenceID = evidenceID
	o.UpdatedBy = updatedBy
	if err := o.transition(StatusCompleted); err != nil {
		return nil, err
	}
	return o.event("ordering.order.completed.v1", ""), nil
}

// Fail is the saga compensating action — rolls back a failed step.
func (o *Order) Fail(reason, causationID, updatedBy string) (*OrderEvent, error) {
	o.FailureReason = reason
	o.CausationID = causationID
	o.UpdatedBy = updatedBy
	if err := o.transition(StatusFailed); err != nil {
		return nil, err
	}
	return o.event("ordering.order.failed.v1", reason), nil
}

// Cancel cancels the order with a reason (saga compensation or user-initiated).
func (o *Order) Cancel(reason, causationID, updatedBy string) (*OrderEvent, error) {
	o.FailureReason = reason
	o.CausationID = causationID
	o.UpdatedBy = updatedBy
	if err := o.transition(StatusCancelled); err != nil {
		return nil, err
	}
	return o.event("ordering.order.cancelled.v1", reason), nil
}
