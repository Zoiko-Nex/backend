package account

import (
	"errors"
	"fmt"
	"time"
)

var (
	ErrInvalidAccountTransition = errors.New("invalid account state transition")
	ErrInvalidAccountType       = errors.New("invalid account type")
	ErrMissingCustomerID        = errors.New("customer ID is required")
	ErrMissingTenantID          = errors.New("tenant ID is required")
	ErrMissingAccountNumber     = errors.New("account number is required")
	ErrMissingCurrencyCode      = errors.New("currency_code is required for credit limit (ZN-ADR-011)")
	ErrVersionConflict          = errors.New("optimistic lock conflict: version mismatch (ZN-ADR-004)")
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

// Account is the aggregate root for a billing account.
//
// MONEY (ZN-ADR-011): CreditLimit is stored as CreditLimitMinorUnits (int64) paired
// with CreditLimitCurrencyCode. The old float64 CreditLimit field has been replaced.
// NEVER use float64 for any monetary value in this struct or its usecases.
//
// TENANCY (ZN-ADR-007): TenantID, BrandID, and DataResidencyRegion are mandatory.
type Account struct {
	AccountID       string
	CustomerID      string
	TenantID        string
	BrandID         string
	AccountNumber   string
	AccountType     string
	CurrencyCode    string
	AccountStatus   string
	ParentAccountID string

	// ADR-011: Credit limit in integer minor units — NEVER float.
	// e.g. CreditLimitMinorUnits=100000, CreditLimitCurrencyCode="USD" → $1,000.00 limit
	CreditLimitMinorUnits   int64  // nullable semantics: 0 = no limit unless HasCreditLimit = true
	CreditLimitCurrencyCode string
	HasCreditLimit          bool   // true when a non-zero credit limit is set

	// Mandatory baseline fields (Appendix A / ZN-ADR-007)
	DataResidencyRegion string
	JurisdictionCode    string
	Version             int
	SourceSystem        string
	CausationID         string
	CreatedBy           string
	UpdatedBy           string
	DeletedAt           *time.Time
	DeletedBy           string

	// Effective period
	EffectiveFrom *time.Time
	EffectiveTo   *time.Time

	// Tracing
	TraceID       string
	CorrelationID string
	EvidenceID    string

	CreatedAt time.Time
	UpdatedAt time.Time
}

// AccountEvent is the domain event payload (ADR-010 naming: domain.entity.action.v1).
type AccountEvent struct {
	AccountID           string    `json:"account_id"`
	CustomerID          string    `json:"customer_id"`
	TenantID            string    `json:"tenant_id"`
	BrandID             string    `json:"brand_id"`
	AccountStatus       string    `json:"account_status"`
	EventType           string    `json:"event_type"`
	DataResidencyRegion string    `json:"data_residency_region"`
	JurisdictionCode    string    `json:"jurisdiction_code,omitempty"`
	CausationID         string    `json:"causation_id,omitempty"`
	CorrelationID       string    `json:"correlation_id,omitempty"`
	Reason              string    `json:"reason,omitempty"`
	Timestamp           time.Time `json:"timestamp"`
}

// Validate enforces mandatory invariants.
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
	if a.DataResidencyRegion == "" {
		return errors.New("data_residency_region is required (ZN-ADR-007)")
	}
	if a.HasCreditLimit && a.CreditLimitCurrencyCode == "" {
		return ErrMissingCurrencyCode
	}
	return nil
}

func (a *Account) transition(to string) error {
	allowed := map[string][]string{
		StatusCreated:   {StatusActive, StatusClosed},
		StatusActive:    {StatusSuspended, StatusClosed},
		StatusSuspended: {StatusActive, StatusClosed},
		StatusClosed:    {},
	}
	targets, ok := allowed[a.AccountStatus]
	if !ok {
		return fmt.Errorf("%w: unknown state %q", ErrInvalidAccountTransition, a.AccountStatus)
	}
	for _, t := range targets {
		if t == to {
			a.AccountStatus = to
			a.Version++
			a.UpdatedAt = time.Now().UTC()
			return nil
		}
	}
	return fmt.Errorf("%w: %q → %q", ErrInvalidAccountTransition, a.AccountStatus, to)
}

func (a *Account) event(eventType, reason string) *AccountEvent {
	return &AccountEvent{
		AccountID:           a.AccountID,
		CustomerID:          a.CustomerID,
		TenantID:            a.TenantID,
		BrandID:             a.BrandID,
		AccountStatus:       a.AccountStatus,
		EventType:           eventType,
		DataResidencyRegion: a.DataResidencyRegion,
		JurisdictionCode:    a.JurisdictionCode,
		CausationID:         a.CausationID,
		CorrelationID:       a.CorrelationID,
		Reason:              reason,
		Timestamp:           a.UpdatedAt,
	}
}

// Open initialises a new Account in CREATED state.
// CreditLimitMinorUnits and CreditLimitCurrencyCode are used for the credit limit.
// Pass creditLimitMinorUnits=0 and hasCredit=false for accounts with no credit limit.
func (a *Account) Open(
	id, customerID, tenantID, brandID, accountNumber, accountType,
	currencyCode, parentAccountID,
	dataResidencyRegion, jurisdictionCode,
	causationID, correlationID, traceID, sourceSystem, createdBy string,
	creditLimitMinorUnits int64, creditLimitCurrencyCode string, hasCredit bool,
) (*AccountEvent, error) {
	a.AccountID = id
	a.CustomerID = customerID
	a.TenantID = tenantID
	a.BrandID = brandID
	a.AccountNumber = accountNumber
	a.AccountType = accountType
	a.CurrencyCode = currencyCode
	a.AccountStatus = StatusCreated
	a.ParentAccountID = parentAccountID
	a.CreditLimitMinorUnits = creditLimitMinorUnits
	a.CreditLimitCurrencyCode = creditLimitCurrencyCode
	a.HasCreditLimit = hasCredit
	a.DataResidencyRegion = dataResidencyRegion
	a.JurisdictionCode = jurisdictionCode
	a.Version = 1
	a.SourceSystem = sourceSystem
	a.CausationID = causationID
	a.CorrelationID = correlationID
	a.TraceID = traceID
	a.CreatedBy = createdBy
	a.UpdatedBy = createdBy
	now := time.Now().UTC()
	a.EffectiveFrom = &now
	a.CreatedAt = now
	a.UpdatedAt = now

	if err := a.Validate(); err != nil {
		return nil, err
	}

	return a.event("customer.account.opened.v1", ""), nil
}

// Activate transitions CREATED → ACTIVE.
func (a *Account) Activate(causationID, updatedBy string) (*AccountEvent, error) {
	a.CausationID = causationID
	a.UpdatedBy = updatedBy
	if err := a.transition(StatusActive); err != nil {
		return nil, err
	}
	return a.event("customer.account.activated.v1", ""), nil
}

// Suspend transitions ACTIVE → SUSPENDED.
func (a *Account) Suspend(reason, causationID, updatedBy string) (*AccountEvent, error) {
	a.CausationID = causationID
	a.UpdatedBy = updatedBy
	if err := a.transition(StatusSuspended); err != nil {
		return nil, err
	}
	return a.event("customer.account.suspended.v1", reason), nil
}

// Reactivate transitions SUSPENDED → ACTIVE.
func (a *Account) Reactivate(causationID, updatedBy string) (*AccountEvent, error) {
	a.CausationID = causationID
	a.UpdatedBy = updatedBy
	if err := a.transition(StatusActive); err != nil {
		return nil, err
	}
	return a.event("customer.account.reactivated.v1", ""), nil
}

// Close transitions to CLOSED (terminal). Records the effective_to date.
func (a *Account) Close(reason, causationID, evidenceID, updatedBy string) (*AccountEvent, error) {
	a.CausationID = causationID
	a.EvidenceID = evidenceID
	a.UpdatedBy = updatedBy
	if err := a.transition(StatusClosed); err != nil {
		return nil, err
	}
	now := a.UpdatedAt
	a.EffectiveTo = &now
	return a.event("customer.account.closed.v1", reason), nil
}

// SetCreditLimit updates the credit limit. Uses integer minor units (ZN-ADR-011).
func (a *Account) SetCreditLimit(minorUnits int64, currencyCode, causationID, updatedBy string) (*AccountEvent, error) {
	if currencyCode == "" {
		return nil, ErrMissingCurrencyCode
	}
	a.CreditLimitMinorUnits = minorUnits
	a.CreditLimitCurrencyCode = currencyCode
	a.HasCreditLimit = minorUnits > 0
	a.CausationID = causationID
	a.UpdatedBy = updatedBy
	a.Version++
	a.UpdatedAt = time.Now().UTC()
	return a.event("customer.account.credit_limit_updated.v1", ""), nil
}
