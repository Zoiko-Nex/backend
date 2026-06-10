package order

import (
	"errors"
	"time"
)

var (
	ErrInvalidLifecycleTransition = errors.New("invalid order lifecycle state transition")
	ErrInvalidOrderType           = errors.New("invalid order type")
	ErrMissingTenantID            = errors.New("tenant ID is required")
	ErrMissingCustomerID          = errors.New("customer ID is required")
	ErrMissingAccountID           = errors.New("account ID is required")
)

// Order lifecycle — per 18-Domain Map §4 and Billing Ecosystem Guide §12.2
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

// Order types cover all billing model combinations from §7
const (
	TypeNewService      = "NEW_SERVICE"
	TypeAddOn           = "ADD_ON"
	TypeUpgrade         = "UPGRADE"
	TypeDowngrade       = "DOWNGRADE"
	TypeCancellation    = "CANCELLATION"
	TypePortIn          = "PORT_IN"
	TypePortOut         = "PORT_OUT"
	TypeSIMReplacement  = "SIM_REPLACEMENT"
	TypeESIMActivation  = "ESIM_ACTIVATION"
	TypeRenewal         = "RENEWAL"
)

var validOrderTypes = map[string]bool{
	TypeNewService: true, TypeAddOn: true, TypeUpgrade: true,
	TypeDowngrade: true, TypeCancellation: true, TypePortIn: true,
	TypePortOut: true, TypeSIMReplacement: true, TypeESIMActivation: true,
	TypeRenewal: true,
}

// Order is the aggregate root for an order lifecycle.
// It uses sagas — each step has a compensating action per the ADR pack P1-5.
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
	// FailureReason holds the compensating action context
	FailureReason    string
	CorrelationID    string
	TraceID          string
	EvidenceID       string
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

type OrderEvent struct {
	OrderID       string    `json:"order_id"`
	TenantID      string    `json:"tenant_id"`
	BrandID       string    `json:"brand_id"`
	CustomerID    string    `json:"customer_id"`
	AccountID     string    `json:"account_id"`
	OrderType     string    `json:"order_type"`
	EventType     string    `json:"event_type"`
	Reason        string    `json:"reason,omitempty"`
	CorrelationID string    `json:"correlation_id"`
	Timestamp     time.Time `json:"timestamp"`
}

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
	return nil
}

func (o *Order) Create(
	id, tenantID, brandID, customerID, accountID, subscriberID,
	orderType, catalogVersionID, policyVersionID, jurisdictionCode,
	countryCode, currencyCode, correlationID, traceID string,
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
	o.CorrelationID = correlationID
	o.TraceID = traceID
	o.CreatedAt = time.Now().UTC()
	o.UpdatedAt = time.Now().UTC()

	if err := o.Validate(); err != nil {
		return nil, err
	}

	return &OrderEvent{
		OrderID: o.OrderID, TenantID: o.TenantID, BrandID: o.BrandID,
		CustomerID: o.CustomerID, AccountID: o.AccountID, OrderType: o.OrderType,
		EventType: "OrderCreated", CorrelationID: o.CorrelationID, Timestamp: o.CreatedAt,
	}, nil
}

func (o *Order) Validate_() (*OrderEvent, error) {
	if o.Status != StatusPending {
		return nil, ErrInvalidLifecycleTransition
	}
	o.Status = StatusValidating
	o.UpdatedAt = time.Now().UTC()
	return o.event("OrderValidating"), nil
}

func (o *Order) Confirm() (*OrderEvent, error) {
	if o.Status != StatusValidating {
		return nil, ErrInvalidLifecycleTransition
	}
	o.Status = StatusConfirmed
	o.UpdatedAt = time.Now().UTC()
	return o.event("OrderConfirmed"), nil
}

func (o *Order) StartProvisioning() (*OrderEvent, error) {
	if o.Status != StatusConfirmed {
		return nil, ErrInvalidLifecycleTransition
	}
	o.Status = StatusProvisioning
	o.UpdatedAt = time.Now().UTC()
	return o.event("OrderProvisioningStarted"), nil
}

func (o *Order) Complete() (*OrderEvent, error) {
	if o.Status != StatusProvisioning {
		return nil, ErrInvalidLifecycleTransition
	}
	o.Status = StatusCompleted
	o.UpdatedAt = time.Now().UTC()
	return o.event("OrderCompleted"), nil
}

func (o *Order) Activate() (*OrderEvent, error) {
	if o.Status != StatusCompleted {
		return nil, ErrInvalidLifecycleTransition
	}
	o.Status = StatusActive
	o.UpdatedAt = time.Now().UTC()
	return o.event("OrderActivated"), nil
}

// Fail records the failure reason for saga compensation.
func (o *Order) Fail(reason string) (*OrderEvent, error) {
	if o.Status == StatusCancelled || o.Status == StatusActive {
		return nil, ErrInvalidLifecycleTransition
	}
	o.Status = StatusFailed
	o.FailureReason = reason
	o.UpdatedAt = time.Now().UTC()
	ev := o.event("OrderFailed")
	ev.Reason = reason
	return ev, nil
}

func (o *Order) Cancel(reason string) (*OrderEvent, error) {
	if o.Status == StatusActive || o.Status == StatusCompleted {
		return nil, ErrInvalidLifecycleTransition
	}
	o.Status = StatusCancelled
	o.FailureReason = reason
	o.UpdatedAt = time.Now().UTC()
	ev := o.event("OrderCancelled")
	ev.Reason = reason
	return ev, nil
}

func (o *Order) event(eventType string) *OrderEvent {
	return &OrderEvent{
		OrderID: o.OrderID, TenantID: o.TenantID, BrandID: o.BrandID,
		CustomerID: o.CustomerID, AccountID: o.AccountID, OrderType: o.OrderType,
		EventType: eventType, CorrelationID: o.CorrelationID, Timestamp: o.UpdatedAt,
	}
}
