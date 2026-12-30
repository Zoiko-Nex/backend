// Package billing defines the Billing & Invoice domain aggregate.
//
// Invoice is a Class A record — once ISSUED, no monetary field may be modified.
// Corrections are made ONLY through:
//   - billing.credit_notes (over-billed)
//   - billing.debit_notes (under-billed)
//   - cancel-and-reissue workflow (for invalid invoices)
//
// ADR references: ZN-ADR-009, ZN-ADR-011, ZN-ADR-012
package billing

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrMissingTenantID      = errors.New("tenant_id is required")
	ErrMissingAccountID     = errors.New("account_id is required")
	ErrMissingCurrencyCode  = errors.New("currency_code is required")
	ErrMissingInvoiceNumber = errors.New("invoice_number is required")
	ErrVersionConflict      = errors.New("optimistic lock conflict: version mismatch (ZN-ADR-004)")
	ErrInvalidTransition    = errors.New("invalid invoice state transition")
	// ErrImmutableAfterIssuance is returned if any code attempts to modify a monetary
	// field on an ISSUED invoice. This enforces the Class A immutability invariant.
	ErrImmutableAfterIssuance = errors.New("invoice is ISSUED — monetary fields are immutable (ZN-ADR-012). Use credit/debit notes for corrections")
	ErrMissingEvidenceID      = errors.New("evidence_id is required before issuing an invoice (ZN-ADR-012)")
	// ErrIdentityRequired is returned when submit or approve is attempted
	// without an authenticated identity. An approval nobody can be named for
	// is not an approval.
	ErrIdentityRequired = errors.New("an authenticated identity is required to submit or approve an invoice")
	// ErrSelfApproval is returned when the identity approving an invoice is the
	// one that submitted it (maker-checker).
	ErrSelfApproval = errors.New("an invoice cannot be approved by the identity that submitted it")

	// The account's jurisdiction and region come from customer-account.
	ErrAccountNotFound            = errors.New("account not found")
	ErrAccountCustomerMismatch    = errors.New("account does not belong to this customer")
	ErrAccountJurisdictionMissing = errors.New("account has no jurisdiction or residency region; set one in customer-account before invoicing")
	ErrAccountLookupUnavailable   = errors.New("could not read the account from customer-account")
	// ErrAccountLookupForbidden: customer-account refused the caller. Invoicing reads
	// the account with the caller's own token, so the caller needs customer read access too.
	ErrAccountLookupForbidden = errors.New("your role cannot read this customer account; creating an invoice also needs customer read access")
	// ErrTaxDeterminationFailed is returned when the tax-jurisdiction service
	// cannot give a decision for a line. Billing must never invent tax or accept
	// a caller-supplied figure in its place (CLAUDE.md P1-7).
	ErrTaxDeterminationFailed = errors.New("tax determination failed; line item not added")
)

// Invoice lifecycle states.
const (
	StatusDraft           = "DRAFT"
	StatusPendingApproval = "PENDING_APPROVAL"
	StatusIssued          = "ISSUED"
	StatusCancelled       = "CANCELLED"
)

// legalInvoiceTransitions defines the canonical invoice state machine.
var legalInvoiceTransitions = map[string][]string{
	StatusDraft:           {StatusPendingApproval, StatusCancelled},
	StatusPendingApproval: {StatusIssued, StatusCancelled},
	StatusIssued:          {StatusCancelled}, // cancel-and-reissue only; no direct monetary edits
	StatusCancelled:       {},
}

// TaxPart is one tax inside a line's tax, as tax-jurisdiction decided it.
type TaxPart struct {
	Name             string `json:"name"`
	RateBps          int64  `json:"rate_bps"`
	AmountMinorUnits int64  `json:"amount_minor_units"`
}

// Invoice is the aggregate root for a billing invoice.
//
// IMMUTABILITY GUARD (ZN-ADR-012):
//   - The guard is enforced by GuardImmutableFields() which must be called
//     by any method that sets a monetary field.
//   - Once Status = "ISSUED", no monetary field (Subtotal, Tax, Total, Currency)
//     may change. This is enforced in the application layer here AND documented
//     as a DB comment for DBA awareness.
//
// MONEY (ZN-ADR-011): All amounts in integer minor units. NO float.
type Invoice struct {
	InvoiceID     string
	TenantID      string
	BrandID       string
	BillCycleID   string
	AccountID     string
	CustomerID    string
	InvoiceNumber string
	Status        string

	// ADR-011: all amounts in integer minor units
	SubtotalMinorUnits  int64
	TaxAmountMinorUnits int64
	TotalMinorUnits     int64
	CurrencyCode        string
	RoundingPolicyID    string

	// FX snapshot (populated if cross-currency billing occurred)
	FXRateID         string
	FXRateSource     string
	FXRateTimestamp  *time.Time
	FXBaseCurrency   string
	FXTargetCurrency string
	FXRateValue      string // stored as string to avoid float (decimal string "1.2345678901")

	// Localisation
	InvoiceLanguageCode string
	InvoiceLocaleCode   string
	TemplateVersionID   string
	LegalTextVersionID  string

	// Tax reference
	TaxDecisionID string

	// Timing
	IssueDate *time.Time
	DueDate   *time.Time
	IssuedAt  *time.Time

	// Class A fields
	ImmutableAfterStatus string
	PolicyVersionID      string
	WorkflowID           string
	ApprovalID           string
	// LedgerEntryID is the finance-fabric-ledger journal entry for this
	// invoice. Nothing posts invoices to the ledger yet (it needs the GL
	// account codes from Finance, backend #109), so this stays empty. Empty
	// means "not posted", never a made-up ID.
	LedgerEntryID string

	// Maker-checker approval record. SubmittedBy is the identity that sent
	// the invoice for approval; ApprovedBy is the different identity that
	// approved and issued it.
	SubmittedBy string
	SubmittedAt *time.Time
	ApprovedBy  string
	ApprovedAt  *time.Time

	// PaymentStatus follows the settled payments and write-offs recorded
	// against the invoice; ClosedAt is when nothing was left to pay.
	PaymentStatus string
	ClosedAt      *time.Time

	// EvidenceID MUST be populated before Issue() is called.
	EvidenceID string

	// Mandatory baseline fields (Appendix A / ZN-ADR-007)
	DataResidencyRegion string
	JurisdictionCode    string
	Version             int
	// LoadedVersion is the version as read from the database at load time.
	// In-memory state transitions (SubmitForApproval, Issue, SetAmounts, …)
	// advance Version, so the repository must CAS against the originally
	// loaded value — not the mutated one — to avoid a spurious version
	// conflict on every update (ZN-ADR-004).
	LoadedVersion int
	SourceSystem  string
	CausationID   string
	CreatedBy     string
	UpdatedBy     string

	// Tracing
	TraceID       string
	CorrelationID string

	CreatedAt time.Time
	UpdatedAt time.Time
}

// InvoiceEvent is the domain event payload (ADR-010 naming).
type InvoiceEvent struct {
	InvoiceID           string     `json:"invoice_id"`
	InvoiceNumber       string     `json:"invoice_number"`
	TenantID            string     `json:"tenant_id"`
	BrandID             string     `json:"brand_id"`
	AccountID           string     `json:"account_id"`
	Status              string     `json:"status"`
	TotalMinorUnits     int64      `json:"total_minor_units"`
	SubtotalMinorUnits  int64      `json:"subtotal_minor_units"`
	TaxAmountMinorUnits int64      `json:"tax_amount_minor_units"`
	CurrencyCode        string     `json:"currency_code"`
	ApprovalID          string     `json:"approval_id,omitempty"`
	ApprovedBy          string     `json:"approved_by,omitempty"`
	EventType           string     `json:"event_type"`
	DataResidencyRegion string     `json:"data_residency_region"`
	JurisdictionCode    string     `json:"jurisdiction_code,omitempty"`
	CausationID         string     `json:"causation_id,omitempty"`
	CorrelationID       string     `json:"correlation_id,omitempty"`
	EvidenceID          string     `json:"evidence_id,omitempty"`
	IssuedAt            *time.Time `json:"issued_at,omitempty"`
	Reason              string     `json:"reason,omitempty"`
	Timestamp           time.Time  `json:"timestamp"`
}

// GuardImmutableFields returns ErrImmutableAfterIssuance if the invoice is already ISSUED.
// Any method that modifies a monetary field MUST call this first.
func (inv *Invoice) GuardImmutableFields() error {
	if inv.Status == StatusIssued {
		return ErrImmutableAfterIssuance
	}
	return nil
}

// Validate enforces mandatory invariants.
func (inv *Invoice) Validate() error {
	if inv.TenantID == "" {
		return ErrMissingTenantID
	}
	if inv.AccountID == "" {
		return ErrMissingAccountID
	}
	if inv.InvoiceNumber == "" {
		return ErrMissingInvoiceNumber
	}
	if inv.CurrencyCode == "" {
		return ErrMissingCurrencyCode
	}
	if inv.DataResidencyRegion == "" {
		return errors.New("data_residency_region is required (ZN-ADR-007)")
	}
	return nil
}

func (inv *Invoice) transition(to string) error {
	targets, ok := legalInvoiceTransitions[inv.Status]
	if !ok {
		return fmt.Errorf("%w: unknown state %q", ErrInvalidTransition, inv.Status)
	}
	for _, t := range targets {
		if t == to {
			inv.Status = to
			inv.Version++
			inv.UpdatedAt = time.Now().UTC()
			return nil
		}
	}
	return fmt.Errorf("%w: %q → %q not permitted", ErrInvalidTransition, inv.Status, to)
}

func (inv *Invoice) event(eventType, reason string) *InvoiceEvent {
	return &InvoiceEvent{
		InvoiceID:           inv.InvoiceID,
		InvoiceNumber:       inv.InvoiceNumber,
		TenantID:            inv.TenantID,
		BrandID:             inv.BrandID,
		AccountID:           inv.AccountID,
		Status:              inv.Status,
		TotalMinorUnits:     inv.TotalMinorUnits,
		SubtotalMinorUnits:  inv.SubtotalMinorUnits,
		TaxAmountMinorUnits: inv.TaxAmountMinorUnits,
		CurrencyCode:        inv.CurrencyCode,
		ApprovalID:          inv.ApprovalID,
		ApprovedBy:          inv.ApprovedBy,
		EventType:           eventType,
		DataResidencyRegion: inv.DataResidencyRegion,
		JurisdictionCode:    inv.JurisdictionCode,
		CausationID:         inv.CausationID,
		CorrelationID:       inv.CorrelationID,
		EvidenceID:          inv.EvidenceID,
		IssuedAt:            inv.IssuedAt,
		Reason:              reason,
		Timestamp:           inv.UpdatedAt,
	}
}

// Create initialises a new Invoice in DRAFT state.
// Amounts must be set via SetAmounts() before the invoice can be issued.
func (inv *Invoice) Create(
	id, tenantID, brandID, billCycleID, accountID, customerID,
	invoiceNumber, currencyCode, roundingPolicyID,
	invoiceLanguageCode, invoiceLocaleCode,
	dataResidencyRegion, jurisdictionCode,
	workflowID, causationID, correlationID, traceID, sourceSystem, createdBy string,
	issueDate, dueDate *time.Time,
) (*InvoiceEvent, error) {
	inv.InvoiceID = id
	inv.TenantID = tenantID
	inv.BrandID = brandID
	inv.BillCycleID = billCycleID
	inv.AccountID = accountID
	inv.CustomerID = customerID
	inv.InvoiceNumber = invoiceNumber
	inv.Status = StatusDraft
	inv.CurrencyCode = currencyCode
	inv.RoundingPolicyID = roundingPolicyID
	inv.InvoiceLanguageCode = invoiceLanguageCode
	inv.InvoiceLocaleCode = invoiceLocaleCode
	inv.ImmutableAfterStatus = StatusIssued
	inv.IssueDate = issueDate
	inv.DueDate = dueDate
	inv.DataResidencyRegion = dataResidencyRegion
	inv.JurisdictionCode = jurisdictionCode
	inv.WorkflowID = workflowID
	inv.Version = 1
	inv.SourceSystem = sourceSystem
	inv.CausationID = causationID
	inv.CorrelationID = correlationID
	inv.TraceID = traceID
	inv.CreatedBy = createdBy
	inv.UpdatedBy = createdBy
	inv.CreatedAt = time.Now().UTC()
	inv.UpdatedAt = time.Now().UTC()

	if err := inv.Validate(); err != nil {
		return nil, err
	}

	return inv.event("billing.invoice.created.v1", ""), nil
}

// SetAmounts sets the monetary amounts on a DRAFT invoice.
// All amounts must be in integer minor units (ZN-ADR-011). NO float allowed.
// Returns ErrImmutableAfterIssuance if the invoice is already ISSUED.
func (inv *Invoice) SetAmounts(
	subtotalMinorUnits, taxAmountMinorUnits, totalMinorUnits int64,
	currencyCode, roundingPolicyID, taxDecisionID,
	causationID, updatedBy string,
) (*InvoiceEvent, error) {
	if err := inv.GuardImmutableFields(); err != nil {
		return nil, err
	}
	// Sanity check: total = subtotal + tax (caller is responsible for correctness)
	if subtotalMinorUnits+taxAmountMinorUnits != totalMinorUnits {
		return nil, fmt.Errorf("billing.Invoice.SetAmounts: subtotal+tax (%d+%d=%d) ≠ total (%d)",
			subtotalMinorUnits, taxAmountMinorUnits, subtotalMinorUnits+taxAmountMinorUnits, totalMinorUnits)
	}
	inv.SubtotalMinorUnits = subtotalMinorUnits
	inv.TaxAmountMinorUnits = taxAmountMinorUnits
	inv.TotalMinorUnits = totalMinorUnits
	inv.CurrencyCode = currencyCode
	inv.RoundingPolicyID = roundingPolicyID
	inv.TaxDecisionID = taxDecisionID
	inv.CausationID = causationID
	inv.UpdatedBy = updatedBy
	inv.Version++
	inv.UpdatedAt = time.Now().UTC()
	return inv.event("billing.invoice.amounts_set.v1", ""), nil
}

// SubmitForApproval transitions DRAFT → PENDING_APPROVAL and records who
// submitted it. submittedBy must be a real authenticated identity.
func (inv *Invoice) SubmitForApproval(causationID, submittedBy string) (*InvoiceEvent, error) {
	if strings.TrimSpace(submittedBy) == "" {
		return nil, ErrIdentityRequired
	}
	if err := inv.transition(StatusPendingApproval); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	inv.SubmittedBy = submittedBy
	inv.SubmittedAt = &now
	inv.CausationID = causationID
	inv.UpdatedBy = submittedBy
	return inv.event("billing.invoice.submitted_for_approval.v1", ""), nil
}

// Issue approves a PENDING_APPROVAL invoice and transitions it to ISSUED.
//
// The approver must be an authenticated identity other than the submitter
// (maker-checker). approvalID identifies this approval decision.
// Requires EvidenceID to be set (ZN-ADR-012: evidence must be recorded first).
//
// LedgerEntryID is deliberately not set here: no ledger posting exists yet,
// and billing must not record one it did not make.
func (inv *Invoice) Issue(approvalID, approvedBy, evidenceID, causationID string, issueDate time.Time) (*InvoiceEvent, error) {
	if evidenceID == "" {
		return nil, ErrMissingEvidenceID
	}
	if strings.TrimSpace(approvedBy) == "" || approvalID == "" {
		return nil, ErrIdentityRequired
	}
	if inv.Status != StatusPendingApproval {
		return nil, fmt.Errorf("%w: %q → %q not permitted (submit for approval first)", ErrInvalidTransition, inv.Status, StatusIssued)
	}
	if strings.TrimSpace(inv.SubmittedBy) == "" {
		// No recorded submitter means no maker to check against.
		return nil, fmt.Errorf("%w: invoice has no recorded submitter (submit for approval first)", ErrInvalidTransition)
	}
	if strings.EqualFold(strings.TrimSpace(approvedBy), strings.TrimSpace(inv.SubmittedBy)) {
		return nil, ErrSelfApproval
	}
	if err := inv.transition(StatusIssued); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	inv.ApprovalID = approvalID
	inv.ApprovedBy = approvedBy
	inv.ApprovedAt = &now
	inv.EvidenceID = evidenceID
	inv.CausationID = causationID
	inv.UpdatedBy = approvedBy
	inv.IssuedAt = &now
	inv.IssueDate = &issueDate
	return inv.event("billing.invoice.issued.v1", ""), nil
}

// Cancel transitions to CANCELLED. Only valid before ISSUED (cancel-and-reissue for ISSUED invoices
// requires creating a new invoice — not calling Cancel directly).
func (inv *Invoice) Cancel(reason, causationID, evidenceID, updatedBy string) (*InvoiceEvent, error) {
	inv.CausationID = causationID
	inv.EvidenceID = evidenceID
	inv.UpdatedBy = updatedBy
	if err := inv.transition(StatusCancelled); err != nil {
		return nil, err
	}
	return inv.event("billing.invoice.cancelled.v1", reason), nil
}
