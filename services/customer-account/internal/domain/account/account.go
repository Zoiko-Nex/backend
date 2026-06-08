package account

import (
	"errors"
	"time"
)

var (
	ErrInvalidAccountTransition = errors.New("invalid account state transition")
	ErrInvalidAccountType       = errors.New("invalid account type")
	ErrMissingCustomerID        = errors.New("customer ID is required")
	ErrMissingTenantID          = errors.New("tenant ID is required")
	ErrMissingAccountNumber     = errors.New("account number is required")
)

const (
	StatusCreated   = "CREATED"
	StatusActive    = "ACTIVE"
	StatusSuspended = "SUSPENDED"
	StatusClosed    = "CLOSED"
)

const (
	TypeRetail     = "RETAIL"
	TypeEnterprise = "ENTERPRISE"
	TypeWholesale  = "WHOLESALE"
	TypePartner    = "PARTNER"
	TypeGovernment = "GOVERNMENT"
	TypeDepartment = "DEPARTMENT"
)

var validAccountTypes = map[string]bool{
	TypeRetail: true, TypeEnterprise: true, TypeWholesale: true,
	TypePartner: true, TypeGovernment: true, TypeDepartment: true,
}

type Account struct {
	AccountID       string
	CustomerID      string
	TenantID        string
	BrandID         string
	AccountNumber   string
	AccountType     string
	CurrencyCode    string
	AccountStatus   string
	CreditLimit     *float64
	ParentAccountID string
	TraceID         string
	CorrelationID   string
	EvidenceID      string
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

type AccountEvent struct {
	AccountID  string    `json:"account_id"`
	CustomerID string    `json:"customer_id"`
	TenantID   string    `json:"tenant_id"`
	BrandID    string    `json:"brand_id"`
	EventType  string    `json:"event_type"`
	Reason     string    `json:"reason,omitempty"`
	Timestamp  time.Time `json:"timestamp"`
}

func (a *Account) Validate() error {
	if a.TenantID == "" {
		return ErrMissingTenantID
	}
	if a.CustomerID == "" {
		return ErrMissingCustomerID
	}
	if a.AccountNumber == "" {
		return ErrMissingAccountNumber
	}
	if !validAccountTypes[a.AccountType] {
		return ErrInvalidAccountType
	}
	return nil
}

func (a *Account) Open(id, customerID, tenantID, brandID, accountNumber, accountType, currencyCode, parentAccountID string, creditLimit *float64, traceID, correlationID string) (*AccountEvent, error) {
	a.AccountID = id
	a.CustomerID = customerID
	a.TenantID = tenantID
	a.BrandID = brandID
	a.AccountNumber = accountNumber
	a.AccountType = accountType
	a.CurrencyCode = currencyCode
	a.AccountStatus = StatusCreated
	a.CreditLimit = creditLimit
	a.ParentAccountID = parentAccountID
	a.TraceID = traceID
	a.CorrelationID = correlationID
	a.CreatedAt = time.Now().UTC()
	a.UpdatedAt = time.Now().UTC()

	if err := a.Validate(); err != nil {
		return nil, err
	}

	return &AccountEvent{AccountID: a.AccountID, CustomerID: a.CustomerID, TenantID: a.TenantID, BrandID: a.BrandID, EventType: "AccountCreated", Timestamp: a.CreatedAt}, nil
}

func (a *Account) Activate() (*AccountEvent, error) {
	if a.AccountStatus != StatusCreated {
		return nil, ErrInvalidAccountTransition
	}
	a.AccountStatus = StatusActive
	a.UpdatedAt = time.Now().UTC()
	return &AccountEvent{AccountID: a.AccountID, CustomerID: a.CustomerID, TenantID: a.TenantID, BrandID: a.BrandID, EventType: "AccountUpdated", Timestamp: a.UpdatedAt}, nil
}

func (a *Account) Suspend(reason string) (*AccountEvent, error) {
	if a.AccountStatus != StatusActive {
		return nil, ErrInvalidAccountTransition
	}
	a.AccountStatus = StatusSuspended
	a.UpdatedAt = time.Now().UTC()
	return &AccountEvent{AccountID: a.AccountID, CustomerID: a.CustomerID, TenantID: a.TenantID, BrandID: a.BrandID, EventType: "AccountUpdated", Reason: reason, Timestamp: a.UpdatedAt}, nil
}

func (a *Account) Close(reason string) (*AccountEvent, error) {
	if a.AccountStatus != StatusSuspended && a.AccountStatus != StatusActive {
		return nil, ErrInvalidAccountTransition
	}
	a.AccountStatus = StatusClosed
	a.UpdatedAt = time.Now().UTC()
	return &AccountEvent{AccountID: a.AccountID, CustomerID: a.CustomerID, TenantID: a.TenantID, BrandID: a.BrandID, EventType: "AccountClosed", Reason: reason, Timestamp: a.UpdatedAt}, nil
}
