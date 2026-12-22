package dunningcase

import (
	"errors"
	"time"

	"zoikonex/dunning-collections-disputes/internal/domain/policy"
)

// ─── Domain Errors ────────────────────────────────────────────────────────────

var (
	ErrCaseNotFound        = errors.New("dunning case not found")
	ErrInvalidTransition   = errors.New("invalid dunning case state transition")
	ErrMissingTenantID     = errors.New("tenant_id is required")
	ErrMissingInvoiceID    = errors.New("invoice_id is required")
	ErrMissingCurrency     = errors.New("currency_code is required")
	ErrUnknownJurisdiction = errors.New("no dunning policy for this jurisdiction: its legal timings must be approved before a dunning case can be opened")
	ErrNegativeAmount      = errors.New("overdue_amount_minor_units must be positive")
	ErrTerminalCase        = errors.New("case is in a terminal state")
	ErrConcurrencyConflict = errors.New("concurrency conflict: case version mismatch")
	ErrRetryLimitReached   = errors.New("maximum payment retry attempts reached")
)

// ─── Status Constants ─────────────────────────────────────────────────────────
// Full lifecycle (per spec):
//
//	PENDING → GRACE_PERIOD → WARNING → FINAL_NOTICE → RESTRICTED → SUSPENDED
//	       → COLLECTIONS → RESOLVED (terminal) | WRITTEN_OFF (terminal)
//
// RESOLVED is reachable from any non-terminal state.
const (
	StatusPending     = "PENDING"
	StatusGracePeriod = "GRACE_PERIOD"
	StatusWarning     = "WARNING"
	StatusFinalNotice = "FINAL_NOTICE"
	StatusRestricted  = "RESTRICTED"
	StatusSuspended   = "SUSPENDED"
	StatusCollections = "COLLECTIONS"
	StatusResolved    = "RESOLVED"
	StatusWrittenOff  = "WRITTEN_OFF"
)

var terminalStatuses = map[string]bool{
	StatusResolved:  true,
	StatusWrittenOff: true,
}

var allowedTransitions = map[string][]string{
	StatusPending:     {StatusGracePeriod, StatusResolved},
	StatusGracePeriod: {StatusWarning, StatusResolved},
	StatusWarning:     {StatusFinalNotice, StatusResolved},
	StatusFinalNotice: {StatusRestricted, StatusResolved},
	StatusRestricted:  {StatusSuspended, StatusResolved},
	StatusSuspended:   {StatusCollections, StatusResolved},
	StatusCollections: {StatusResolved, StatusWrittenOff},
}

func canTransition(from, to string) bool {
	for _, a := range allowedTransitions[from] {
		if a == to {
			return true
		}
	}
	return false
}

// ─── Aggregate ────────────────────────────────────────────────────────────────

type DunningCase struct {
	ID                      string     `json:"id"`
	TenantID                string     `json:"tenant_id"`
	BrandID                 string     `json:"brand_id"`
	JurisdictionCode        string     `json:"jurisdiction_code"`
	DataResidencyRegion     string     `json:"data_residency_region"`
	InvoiceID               string     `json:"invoice_id"`
	CustomerID              string     `json:"customer_id"`
	AccountID               string     `json:"account_id"`
	OverdueAmountMinorUnits int64      `json:"overdue_amount_minor_units"`
	CurrencyCode            string     `json:"currency_code"`
	Status                  string     `json:"status"`

	// Dunning tracking
	RetryCount        int        `json:"retry_count"`
	LastRetryAt       *time.Time `json:"last_retry_at,omitempty"`
	GracePeriodEndsAt *time.Time `json:"grace_period_ends_at,omitempty"`
	RestrictedAt      *time.Time `json:"restricted_at,omitempty"`
	SuspendedAt       *time.Time `json:"suspended_at,omitempty"`
	NextActionDueAt   *time.Time `json:"next_action_due_at,omitempty"`

	// Collections / resolution
	CollectionsRef    string     `json:"collections_ref,omitempty"`
	ResolvedAt        *time.Time `json:"resolved_at,omitempty"`
	ResolutionReason  string     `json:"resolution_reason,omitempty"`
	WriteOffJournalID string     `json:"write_off_journal_id,omitempty"`

	// Jurisdiction policy (resolved at open, not persisted separately)
	JurisdictionPolicy *policy.JurisdictionPolicy `json:"jurisdiction_policy,omitempty"`

	// Audit
	CorrelationID string    `json:"correlation_id"`
	CausationID   string    `json:"causation_id,omitempty"`
	CreatedBy     string    `json:"created_by"`
	UpdatedBy     string    `json:"updated_by"`
	Version       int       `json:"version"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// ─── Domain Event ─────────────────────────────────────────────────────────────

type CaseEvent struct {
	CaseID             string    `json:"case_id"`
	TenantID           string    `json:"tenant_id"`
	InvoiceID          string    `json:"invoice_id"`
	EventType          string    `json:"event_type"`
	PreviousStatus     string    `json:"previous_status,omitempty"`
	NewStatus          string    `json:"new_status"`
	CurrencyCode       string    `json:"currency_code"`
	AmountMinorUnits   int64     `json:"amount_minor_units"`
	JurisdictionCode   string    `json:"jurisdiction_code,omitempty"`
	RequiresCourtOrder bool      `json:"requires_court_order,omitempty"`
	OccurredAt         time.Time `json:"occurred_at"`
}

// ─── Open ─────────────────────────────────────────────────────────────────────

func Open(tenantID, brandID, jurisdictionCode, invoiceID, customerID, accountID, currencyCode, correlationID, causationID, createdBy string, overdueAmount int64) (*DunningCase, *CaseEvent, error) {
	if tenantID == "" {
		return nil, nil, ErrMissingTenantID
	}
	if invoiceID == "" {
		return nil, nil, ErrMissingInvoiceID
	}
	if currencyCode == "" {
		return nil, nil, ErrMissingCurrency
	}
	if overdueAmount <= 0 {
		return nil, nil, ErrNegativeAmount
	}

	p, ok := policy.Lookup(jurisdictionCode)
	if !ok {
		return nil, nil, ErrUnknownJurisdiction
	}

	dc := &DunningCase{
		TenantID:                tenantID,
		BrandID:                 brandID,
		JurisdictionCode:        jurisdictionCode,
		DataResidencyRegion:     "us-east-1",
		InvoiceID:               invoiceID,
		CustomerID:              customerID,
		AccountID:               accountID,
		OverdueAmountMinorUnits: overdueAmount,
		CurrencyCode:            currencyCode,
		Status:                  StatusPending,
		RetryCount:              0,
		JurisdictionPolicy:      &p,
		CorrelationID:           correlationID,
		CausationID:             causationID,
		CreatedBy:               createdBy,
		UpdatedBy:               createdBy,
		Version:                 1,
	}

	event := &CaseEvent{
		TenantID:           tenantID,
		InvoiceID:          invoiceID,
		EventType:          "CaseOpened",
		NewStatus:          StatusPending,
		CurrencyCode:       currencyCode,
		AmountMinorUnits:   overdueAmount,
		JurisdictionCode:   jurisdictionCode,
		RequiresCourtOrder: p.RequiresCourtOrder,
		OccurredAt:         time.Now().UTC(),
	}

	return dc, event, nil
}

// ─── State Transitions ────────────────────────────────────────────────────────

func (dc *DunningCase) transitionTo(newStatus, updatedBy string) (*CaseEvent, error) {
	if !canTransition(dc.Status, newStatus) {
		return nil, ErrInvalidTransition
	}
	prev := dc.Status
	dc.Status = newStatus
	dc.UpdatedBy = updatedBy
	dc.Version++
	dc.UpdatedAt = time.Now().UTC()

	return &CaseEvent{
		CaseID:           dc.ID,
		TenantID:         dc.TenantID,
		InvoiceID:        dc.InvoiceID,
		PreviousStatus:   prev,
		NewStatus:        newStatus,
		CurrencyCode:     dc.CurrencyCode,
		AmountMinorUnits: dc.OverdueAmountMinorUnits,
		JurisdictionCode: dc.JurisdictionCode,
		OccurredAt:       time.Now().UTC(),
	}, nil
}

// StartGracePeriod begins the grace period. Deadline is set from jurisdiction policy.
func (dc *DunningCase) StartGracePeriod(updatedBy string) (*CaseEvent, error) {
	event, err := dc.transitionTo(StatusGracePeriod, updatedBy)
	if err != nil {
		return nil, err
	}
	p := policy.Resolve(dc.JurisdictionCode)
	deadline := p.GracePeriodEnd(time.Now().UTC())
	dc.GracePeriodEndsAt = &deadline
	dc.NextActionDueAt = &deadline
	event.EventType = "GracePeriodStarted"
	return event, nil
}

// IssueWarning issues a formal payment warning.
func (dc *DunningCase) IssueWarning(updatedBy string) (*CaseEvent, error) {
	event, err := dc.transitionTo(StatusWarning, updatedBy)
	if err != nil {
		return nil, err
	}
	p := policy.Resolve(dc.JurisdictionCode)
	deadline := p.WarningDeadline(time.Now().UTC())
	dc.NextActionDueAt = &deadline
	event.EventType = "WarningIssued"
	return event, nil
}

// SendFinalNotice sends the final notice before service restriction.
func (dc *DunningCase) SendFinalNotice(updatedBy string) (*CaseEvent, error) {
	event, err := dc.transitionTo(StatusFinalNotice, updatedBy)
	if err != nil {
		return nil, err
	}
	p := policy.Resolve(dc.JurisdictionCode)
	deadline := p.FinalNoticeDeadline(time.Now().UTC())
	dc.NextActionDueAt = &deadline
	event.EventType = "FinalNoticeSent"
	return event, nil
}

// RestrictService restricts the customer's service access.
func (dc *DunningCase) RestrictService(updatedBy string) (*CaseEvent, error) {
	event, err := dc.transitionTo(StatusRestricted, updatedBy)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	dc.RestrictedAt = &now
	event.EventType = "ServiceRestricted"
	return event, nil
}

// SuspendService fully suspends the customer's service.
func (dc *DunningCase) SuspendService(updatedBy string) (*CaseEvent, error) {
	event, err := dc.transitionTo(StatusSuspended, updatedBy)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	dc.SuspendedAt = &now
	event.EventType = "ServiceSuspended"
	return event, nil
}

// HandToCollections hands the case to an external collections agency.
func (dc *DunningCase) HandToCollections(collectionsRef, updatedBy string) (*CaseEvent, error) {
	event, err := dc.transitionTo(StatusCollections, updatedBy)
	if err != nil {
		return nil, err
	}
	dc.CollectionsRef = collectionsRef
	event.EventType = "HandedToCollections"
	return event, nil
}

// Resolve marks the case resolved (payment received or settled).
func (dc *DunningCase) Resolve(reason, updatedBy string) (*CaseEvent, error) {
	event, err := dc.transitionTo(StatusResolved, updatedBy)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	dc.ResolvedAt = &now
	dc.ResolutionReason = reason
	event.EventType = "CaseResolved"
	return event, nil
}

// WriteOff writes the debt off as uncollectable. Must link a finance journal entry.
func (dc *DunningCase) WriteOff(journalID, updatedBy string) (*CaseEvent, error) {
	event, err := dc.transitionTo(StatusWrittenOff, updatedBy)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	dc.ResolvedAt = &now
	dc.WriteOffJournalID = journalID
	event.EventType = "CaseWrittenOff"
	return event, nil
}

// RetryPayment attempts a payment retry. Does not change status.
// Returns an event so the payment processor can act on it.
func (dc *DunningCase) RetryPayment(updatedBy string) (*CaseEvent, error) {
	if terminalStatuses[dc.Status] {
		return nil, ErrTerminalCase
	}
	p := policy.Resolve(dc.JurisdictionCode)
	if dc.RetryCount >= p.MaxPaymentRetries {
		return nil, ErrRetryLimitReached
	}
	dc.RetryCount++
	now := time.Now().UTC()
	dc.LastRetryAt = &now
	dc.UpdatedBy = updatedBy
	dc.UpdatedAt = now
	dc.Version++

	return &CaseEvent{
		CaseID:           dc.ID,
		TenantID:         dc.TenantID,
		InvoiceID:        dc.InvoiceID,
		EventType:        "PaymentRetryAttempted",
		NewStatus:        dc.Status,
		CurrencyCode:     dc.CurrencyCode,
		AmountMinorUnits: dc.OverdueAmountMinorUnits,
		OccurredAt:       now,
	}, nil
}
