package billing

import (
	"errors"
	"fmt"
	"time"
)

// Bill cycle lifecycle states.
const (
	BillCycleOpen     = "OPEN"
	BillCycleClosed   = "CLOSED"
	BillCycleInvoiced = "INVOICED"
)

var (
	ErrMissingCustomerID = errors.New("customer_id is required")
	ErrInvalidCycleType  = errors.New("cycle_type must be one of MONTHLY, QUARTERLY, ANNUAL, CUSTOM")
	ErrInvalidCycleDates = errors.New("cycle_end_at must be after cycle_start_at")
)

var validCycleTypes = map[string]bool{
	"MONTHLY": true, "QUARTERLY": true, "ANNUAL": true, "CUSTOM": true,
}

var legalBillCycleTransitions = map[string][]string{
	BillCycleOpen:     {BillCycleClosed},
	BillCycleClosed:   {BillCycleInvoiced, BillCycleOpen}, // reopen permitted before invoicing
	BillCycleInvoiced: {},
}

// BillCycle is a Class B aggregate: a billing window for one account. Invoices
// are composed against a cycle; once INVOICED the cycle is terminal.
type BillCycle struct {
	BillCycleID         string
	TenantID            string
	BrandID             string
	DataResidencyRegion string
	JurisdictionCode    string
	AccountID           string
	CustomerID          string
	CycleType           string
	CycleStartAt        time.Time
	CycleEndAt          time.Time
	Status              string
	Version             int
	CorrelationID       string
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// BillCycleEvent is the domain event payload (ADR-010 naming).
type BillCycleEvent struct {
	BillCycleID         string    `json:"bill_cycle_id"`
	TenantID            string    `json:"tenant_id"`
	BrandID             string    `json:"brand_id"`
	AccountID           string    `json:"account_id"`
	CustomerID          string    `json:"customer_id"`
	Status              string    `json:"status"`
	EventType           string    `json:"event_type"`
	DataResidencyRegion string    `json:"data_residency_region"`
	CorrelationID       string    `json:"correlation_id,omitempty"`
	Timestamp           time.Time `json:"timestamp"`
}

func (b *BillCycle) event(eventType string) *BillCycleEvent {
	return &BillCycleEvent{
		BillCycleID:         b.BillCycleID,
		TenantID:            b.TenantID,
		BrandID:             b.BrandID,
		AccountID:           b.AccountID,
		CustomerID:          b.CustomerID,
		Status:              b.Status,
		EventType:           eventType,
		DataResidencyRegion: b.DataResidencyRegion,
		CorrelationID:       b.CorrelationID,
		Timestamp:           b.UpdatedAt,
	}
}

func (b *BillCycle) transition(to string) error {
	targets, ok := legalBillCycleTransitions[b.Status]
	if !ok {
		return fmt.Errorf("%w: unknown state %q", ErrInvalidTransition, b.Status)
	}
	for _, t := range targets {
		if t == to {
			b.Status = to
			b.Version++
			b.UpdatedAt = time.Now().UTC()
			return nil
		}
	}
	return fmt.Errorf("%w: %q → %q not permitted", ErrInvalidTransition, b.Status, to)
}

// Open initialises a new bill cycle in OPEN state.
func (b *BillCycle) Open(
	id, tenantID, brandID, accountID, customerID, cycleType,
	dataResidencyRegion, jurisdictionCode, correlationID string,
	cycleStartAt, cycleEndAt time.Time,
) (*BillCycleEvent, error) {
	if tenantID == "" {
		return nil, ErrMissingTenantID
	}
	if accountID == "" {
		return nil, ErrMissingAccountID
	}
	if customerID == "" {
		return nil, ErrMissingCustomerID
	}
	if cycleType == "" {
		cycleType = "MONTHLY"
	}
	if !validCycleTypes[cycleType] {
		return nil, ErrInvalidCycleType
	}
	if !cycleEndAt.After(cycleStartAt) {
		return nil, ErrInvalidCycleDates
	}
	if dataResidencyRegion == "" {
		dataResidencyRegion = "us-east-1"
	}

	b.BillCycleID = id
	b.TenantID = tenantID
	b.BrandID = brandID
	b.AccountID = accountID
	b.CustomerID = customerID
	b.CycleType = cycleType
	b.DataResidencyRegion = dataResidencyRegion
	b.JurisdictionCode = jurisdictionCode
	b.CorrelationID = correlationID
	b.CycleStartAt = cycleStartAt
	b.CycleEndAt = cycleEndAt
	b.Status = BillCycleOpen
	b.Version = 1
	b.CreatedAt = time.Now().UTC()
	b.UpdatedAt = b.CreatedAt
	return b.event("billing.bill_cycle.opened.v1"), nil
}

// Close transitions OPEN → CLOSED (no more invoices may be drafted against it).
func (b *BillCycle) Close() (*BillCycleEvent, error) {
	if err := b.transition(BillCycleClosed); err != nil {
		return nil, err
	}
	return b.event("billing.bill_cycle.closed.v1"), nil
}

// MarkInvoiced transitions CLOSED → INVOICED (terminal).
func (b *BillCycle) MarkInvoiced() (*BillCycleEvent, error) {
	if err := b.transition(BillCycleInvoiced); err != nil {
		return nil, err
	}
	return b.event("billing.bill_cycle.invoiced.v1"), nil
}
