package dispute

import (
	"errors"
	"time"
)

// ─── Domain Errors ────────────────────────────────────────────────────────────

var (
	ErrDisputeNotFound   = errors.New("dispute not found")
	ErrInvalidTransition = errors.New("invalid dispute state transition")
	ErrMissingTenantID   = errors.New("tenant_id is required")
	ErrMissingInvoiceID  = errors.New("invoice_id is required")
	ErrInvalidReason     = errors.New("invalid dispute_reason")
	ErrNegativeAmount    = errors.New("disputed_amount_minor_units must be positive")
	ErrTerminalDispute   = errors.New("dispute is in a terminal state")
)

// ─── Status Constants ─────────────────────────────────────────────────────────
// Lifecycle (full spec):
//
//	OPEN → INVESTIGATING → RESOLVED_IN_FAVOUR  → CLOSED
//	                     → RESOLVED_AGAINST    → CLOSED
//	                     → PARTIALLY_ADJUSTED  → CLOSED
//	                     → WRITTEN_OFF         → CLOSED
//
// WRITTEN_OFF: bad debt on the disputed amount — no refund, amount written off.
const (
	StatusOpen              = "OPEN"
	StatusInvestigating     = "INVESTIGATING"
	StatusResolvedInFavour  = "RESOLVED_IN_FAVOUR"
	StatusResolvedAgainst   = "RESOLVED_AGAINST"
	StatusPartiallyAdjusted = "PARTIALLY_ADJUSTED"
	StatusWrittenOff        = "WRITTEN_OFF"
	StatusClosed            = "CLOSED"
)

const (
	ReasonIncorrectAmount    = "INCORRECT_AMOUNT"
	ReasonServiceNotReceived = "SERVICE_NOT_RECEIVED"
	ReasonAlreadyPaid        = "ALREADY_PAID"
	ReasonUnauthorizedCharge = "UNAUTHORIZED_CHARGE"
	ReasonOther              = "OTHER"
)

var validReasons = map[string]bool{
	ReasonIncorrectAmount:    true,
	ReasonServiceNotReceived: true,
	ReasonAlreadyPaid:        true,
	ReasonUnauthorizedCharge: true,
	ReasonOther:              true,
}

var allowedTransitions = map[string][]string{
	StatusOpen:              {StatusInvestigating, StatusResolvedInFavour, StatusResolvedAgainst, StatusPartiallyAdjusted, StatusWrittenOff},
	StatusInvestigating:     {StatusResolvedInFavour, StatusResolvedAgainst, StatusPartiallyAdjusted, StatusWrittenOff},
	StatusResolvedInFavour:  {StatusClosed},
	StatusResolvedAgainst:   {StatusClosed},
	StatusPartiallyAdjusted: {StatusClosed},
	StatusWrittenOff:        {StatusClosed},
	// StatusClosed is terminal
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

type Dispute struct {
	ID                       string     `json:"id"`
	TenantID                 string     `json:"tenant_id"`
	BrandID                  string     `json:"brand_id"`
	DataResidencyRegion      string     `json:"data_residency_region"`
	InvoiceID                string     `json:"invoice_id"`
	CustomerID               string     `json:"customer_id"`
	DunningCaseID            string     `json:"dunning_case_id,omitempty"`
	DisputeReason            string     `json:"dispute_reason"`
	Description              string     `json:"description,omitempty"`
	Status                   string     `json:"status"`
	DisputedAmountMinorUnits int64      `json:"disputed_amount_minor_units"`
	AdjustedAmountMinorUnits *int64     `json:"adjusted_amount_minor_units,omitempty"`
	CurrencyCode             string     `json:"currency_code"`
	AssignedTo               string     `json:"assigned_to,omitempty"`
	ResolutionNotes          string     `json:"resolution_notes,omitempty"`

	// evidence_id links to the evidence-ledger service (external reference).
	// Evidence items (local pack) are loaded separately via evidence domain.
	EvidenceID string `json:"evidence_id,omitempty"`

	// Credit/debit note reference created by finance-fabric-ledger on resolution.
	CreditNoteRef string `json:"credit_note_ref,omitempty"`

	ResolvedAt *time.Time `json:"resolved_at,omitempty"`
	ClosedAt   *time.Time `json:"closed_at,omitempty"`

	CorrelationID string    `json:"correlation_id"`
	CausationID   string    `json:"causation_id,omitempty"`
	CreatedBy     string    `json:"created_by"`
	UpdatedBy     string    `json:"updated_by"`
	Version       int       `json:"version"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// ─── Domain Event ─────────────────────────────────────────────────────────────

type DisputeEvent struct {
	DisputeID                string    `json:"dispute_id"`
	TenantID                 string    `json:"tenant_id"`
	InvoiceID                string    `json:"invoice_id"`
	EventType                string    `json:"event_type"`
	PrevStatus               string    `json:"previous_status,omitempty"`
	NewStatus                string    `json:"new_status"`
	DisputedAmountMinorUnits int64     `json:"disputed_amount_minor_units"`
	AdjustedAmountMinorUnits *int64    `json:"adjusted_amount_minor_units,omitempty"`
	CurrencyCode             string    `json:"currency_code"`
	// CreditNoteRequired signals finance-fabric-ledger to issue a credit note.
	CreditNoteRequired       bool      `json:"credit_note_required,omitempty"`
	OccurredAt               time.Time `json:"occurred_at"`
}

// ─── Open ─────────────────────────────────────────────────────────────────────

func Open(tenantID, brandID, invoiceID, customerID, dunningCaseID, reason, description, currencyCode, correlationID, causationID, createdBy string, disputedAmount int64) (*Dispute, *DisputeEvent, error) {
	if tenantID == "" {
		return nil, nil, ErrMissingTenantID
	}
	if invoiceID == "" {
		return nil, nil, ErrMissingInvoiceID
	}
	if !validReasons[reason] {
		return nil, nil, ErrInvalidReason
	}
	if disputedAmount <= 0 {
		return nil, nil, ErrNegativeAmount
	}

	d := &Dispute{
		TenantID:                 tenantID,
		BrandID:                  brandID,
		DataResidencyRegion:      "us-east-1",
		InvoiceID:                invoiceID,
		CustomerID:               customerID,
		DunningCaseID:            dunningCaseID,
		DisputeReason:            reason,
		Description:              description,
		Status:                   StatusOpen,
		DisputedAmountMinorUnits: disputedAmount,
		CurrencyCode:             currencyCode,
		CorrelationID:            correlationID,
		CausationID:              causationID,
		CreatedBy:                createdBy,
		UpdatedBy:                createdBy,
		Version:                  1,
	}

	event := &DisputeEvent{
		TenantID:                 tenantID,
		InvoiceID:                invoiceID,
		EventType:                "DisputeOpened",
		NewStatus:                StatusOpen,
		DisputedAmountMinorUnits: disputedAmount,
		CurrencyCode:             currencyCode,
		OccurredAt:               time.Now().UTC(),
	}

	return d, event, nil
}

// ─── State Transitions ────────────────────────────────────────────────────────

func (d *Dispute) transitionTo(newStatus, updatedBy string) (*DisputeEvent, error) {
	if !canTransition(d.Status, newStatus) {
		return nil, ErrInvalidTransition
	}
	prev := d.Status
	d.Status = newStatus
	d.UpdatedBy = updatedBy
	d.Version++
	d.UpdatedAt = time.Now().UTC()

	return &DisputeEvent{
		DisputeID:                d.ID,
		TenantID:                 d.TenantID,
		InvoiceID:                d.InvoiceID,
		PrevStatus:               prev,
		NewStatus:                newStatus,
		DisputedAmountMinorUnits: d.DisputedAmountMinorUnits,
		CurrencyCode:             d.CurrencyCode,
		OccurredAt:               time.Now().UTC(),
	}, nil
}

func (d *Dispute) Investigate(assignedTo, updatedBy string) (*DisputeEvent, error) {
	event, err := d.transitionTo(StatusInvestigating, updatedBy)
	if err != nil {
		return nil, err
	}
	d.AssignedTo = assignedTo
	event.EventType = "DisputeInvestigating"
	return event, nil
}

// ResolveInFavour: customer was right — emit credit note signal to finance service.
func (d *Dispute) ResolveInFavour(notes, evidenceID, updatedBy string) (*DisputeEvent, error) {
	event, err := d.transitionTo(StatusResolvedInFavour, updatedBy)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	d.ResolvedAt = &now
	d.ResolutionNotes = notes
	d.EvidenceID = evidenceID
	event.EventType = "DisputeResolvedInFavour"
	event.CreditNoteRequired = true // signals finance-fabric-ledger
	return event, nil
}

func (d *Dispute) ResolveAgainst(notes, updatedBy string) (*DisputeEvent, error) {
	event, err := d.transitionTo(StatusResolvedAgainst, updatedBy)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	d.ResolvedAt = &now
	d.ResolutionNotes = notes
	event.EventType = "DisputeResolvedAgainst"
	return event, nil
}

// PartiallyAdjust: partial credit — emit credit note signal for adjusted amount.
func (d *Dispute) PartiallyAdjust(adjustedAmount int64, notes, updatedBy string) (*DisputeEvent, error) {
	event, err := d.transitionTo(StatusPartiallyAdjusted, updatedBy)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	d.ResolvedAt = &now
	d.AdjustedAmountMinorUnits = &adjustedAmount
	d.ResolutionNotes = notes
	event.EventType = "DisputePartiallyAdjusted"
	event.AdjustedAmountMinorUnits = &adjustedAmount
	event.CreditNoteRequired = true // partial credit note
	return event, nil
}

// WriteOff: bad debt on the dispute — amount is written off, no refund.
func (d *Dispute) WriteOff(notes, updatedBy string) (*DisputeEvent, error) {
	event, err := d.transitionTo(StatusWrittenOff, updatedBy)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	d.ResolvedAt = &now
	d.ResolutionNotes = notes
	event.EventType = "DisputeWrittenOff"
	return event, nil
}

func (d *Dispute) Close(updatedBy string) (*DisputeEvent, error) {
	event, err := d.transitionTo(StatusClosed, updatedBy)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	d.ClosedAt = &now
	event.EventType = "DisputeClosed"
	return event, nil
}
