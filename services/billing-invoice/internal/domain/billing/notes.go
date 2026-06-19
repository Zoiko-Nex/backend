package billing

import (
	"errors"
	"time"
)

// Credit/debit note statuses.
const (
	NoteIssued   = "ISSUED"
	NoteApplied  = "APPLIED"
	NoteRefunded = "REFUNDED" // credit notes
	NoteDisputed = "DISPUTED" // debit notes
	NoteVoided   = "VOIDED"
)

var (
	ErrMissingReasonCode = errors.New("reason_code is required")
	ErrMissingNoteNumber = errors.New("note number is required")
	ErrNoteAmountMismatch = errors.New("total = amount + tax must hold for the note")
	// Corrections are only meaningful against an issued invoice (ZN-ADR-012:
	// monetary fields are immutable post-issuance, so adjustments flow via notes).
	ErrInvoiceNotIssued = errors.New("invoice must be ISSUED before a credit/debit note can be raised")
)

// CreditNote reduces the amount owed against an ISSUED invoice (over-billing).
type CreditNote struct {
	CreditNoteID         string
	TenantID             string
	BrandID              string
	DataResidencyRegion  string
	InvoiceID            string
	CreditNoteNumber     string
	ReasonCode           string
	ReasonDescription    string
	AmountMinorUnits     int64
	TaxCreditMinorUnits  int64
	TotalCreditMinorUnits int64
	CurrencyCode         string
	Status               string
	TaxDecisionID        string
	EvidenceID           string
	CorrelationID        string
	IssuedAt             time.Time
	Version              int
}

// DebitNote increases the amount owed against an ISSUED invoice (under-billing).
type DebitNote struct {
	DebitNoteID         string
	TenantID            string
	BrandID             string
	DataResidencyRegion string
	InvoiceID           string
	DebitNoteNumber     string
	ReasonCode          string
	ReasonDescription   string
	AmountMinorUnits    int64
	TaxDebitMinorUnits  int64
	TotalDebitMinorUnits int64
	CurrencyCode        string
	Status              string
	TaxDecisionID       string
	EvidenceID          string
	CorrelationID       string
	IssuedAt            time.Time
	Version             int
}

// NoteEvent is the domain event payload for credit/debit notes.
type NoteEvent struct {
	NoteID              string    `json:"note_id"`
	NoteNumber          string    `json:"note_number"`
	InvoiceID           string    `json:"invoice_id"`
	TenantID            string    `json:"tenant_id"`
	BrandID             string    `json:"brand_id"`
	TotalMinorUnits     int64     `json:"total_minor_units"`
	CurrencyCode        string    `json:"currency_code"`
	ReasonCode          string    `json:"reason_code"`
	Status              string    `json:"status"`
	EventType           string    `json:"event_type"`
	DataResidencyRegion string    `json:"data_residency_region"`
	CorrelationID       string    `json:"correlation_id,omitempty"`
	Timestamp           time.Time `json:"timestamp"`
}

// NewCreditNote builds an ISSUED credit note against an issued invoice. The
// caller must pass the parent invoice so the currency/tenant/brand are inherited
// and the issuance precondition is enforced.
func NewCreditNote(
	id string, inv *Invoice,
	noteNumber, reasonCode, reasonDescription string,
	amountMinorUnits, taxCreditMinorUnits int64,
	taxDecisionID, evidenceID, correlationID string,
) (*CreditNote, *NoteEvent, error) {
	if inv.Status != StatusIssued {
		return nil, nil, ErrInvoiceNotIssued
	}
	if noteNumber == "" {
		return nil, nil, ErrMissingNoteNumber
	}
	if reasonCode == "" {
		return nil, nil, ErrMissingReasonCode
	}
	total := amountMinorUnits + taxCreditMinorUnits
	now := time.Now().UTC()
	cn := &CreditNote{
		CreditNoteID:          id,
		TenantID:              inv.TenantID,
		BrandID:               inv.BrandID,
		DataResidencyRegion:   inv.DataResidencyRegion,
		InvoiceID:             inv.InvoiceID,
		CreditNoteNumber:      noteNumber,
		ReasonCode:            reasonCode,
		ReasonDescription:     reasonDescription,
		AmountMinorUnits:      amountMinorUnits,
		TaxCreditMinorUnits:   taxCreditMinorUnits,
		TotalCreditMinorUnits: total,
		CurrencyCode:          inv.CurrencyCode,
		Status:                NoteIssued,
		TaxDecisionID:         taxDecisionID,
		EvidenceID:            evidenceID,
		CorrelationID:         correlationID,
		IssuedAt:              now,
		Version:               1,
	}
	evt := &NoteEvent{
		NoteID: cn.CreditNoteID, NoteNumber: cn.CreditNoteNumber, InvoiceID: cn.InvoiceID,
		TenantID: cn.TenantID, BrandID: cn.BrandID, TotalMinorUnits: cn.TotalCreditMinorUnits,
		CurrencyCode: cn.CurrencyCode, ReasonCode: cn.ReasonCode, Status: cn.Status,
		EventType: "billing.credit_note.issued.v1", DataResidencyRegion: cn.DataResidencyRegion,
		CorrelationID: cn.CorrelationID, Timestamp: now,
	}
	return cn, evt, nil
}

// NewDebitNote builds an ISSUED debit note against an issued invoice.
func NewDebitNote(
	id string, inv *Invoice,
	noteNumber, reasonCode, reasonDescription string,
	amountMinorUnits, taxDebitMinorUnits int64,
	taxDecisionID, evidenceID, correlationID string,
) (*DebitNote, *NoteEvent, error) {
	if inv.Status != StatusIssued {
		return nil, nil, ErrInvoiceNotIssued
	}
	if noteNumber == "" {
		return nil, nil, ErrMissingNoteNumber
	}
	if reasonCode == "" {
		return nil, nil, ErrMissingReasonCode
	}
	total := amountMinorUnits + taxDebitMinorUnits
	now := time.Now().UTC()
	dn := &DebitNote{
		DebitNoteID:          id,
		TenantID:             inv.TenantID,
		BrandID:              inv.BrandID,
		DataResidencyRegion:  inv.DataResidencyRegion,
		InvoiceID:            inv.InvoiceID,
		DebitNoteNumber:      noteNumber,
		ReasonCode:           reasonCode,
		ReasonDescription:    reasonDescription,
		AmountMinorUnits:     amountMinorUnits,
		TaxDebitMinorUnits:   taxDebitMinorUnits,
		TotalDebitMinorUnits: total,
		CurrencyCode:         inv.CurrencyCode,
		Status:               NoteIssued,
		TaxDecisionID:        taxDecisionID,
		EvidenceID:           evidenceID,
		CorrelationID:        correlationID,
		IssuedAt:             now,
		Version:              1,
	}
	evt := &NoteEvent{
		NoteID: dn.DebitNoteID, NoteNumber: dn.DebitNoteNumber, InvoiceID: dn.InvoiceID,
		TenantID: dn.TenantID, BrandID: dn.BrandID, TotalMinorUnits: dn.TotalDebitMinorUnits,
		CurrencyCode: dn.CurrencyCode, ReasonCode: dn.ReasonCode, Status: dn.Status,
		EventType: "billing.debit_note.issued.v1", DataResidencyRegion: dn.DataResidencyRegion,
		CorrelationID: dn.CorrelationID, Timestamp: now,
	}
	return dn, evt, nil
}
