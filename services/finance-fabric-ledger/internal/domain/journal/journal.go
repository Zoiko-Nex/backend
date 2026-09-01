package journal

import (
	"errors"
	"time"
)

var (
	ErrMissingTenantID        = errors.New("tenant ID is required")
	ErrMissingSourceAggregate = errors.New("source aggregate type and ID are required")
	ErrMissingCurrency        = errors.New("currency code is required")
	ErrImbalancedEntry        = errors.New("journal entry is not balanced: total debits must equal total credits")
	ErrEmptyLines             = errors.New("journal entry must have at least two lines")
	ErrInvalidEntryType       = errors.New("invalid entry type")
	ErrInvalidDebitCredit     = errors.New("debit_credit must be D or C")
	ErrNegativeAmount         = errors.New("amount must be non-negative")
	ErrAlreadyReversed        = errors.New("entry has already been reversed")
	ErrLineCurrencyMismatch   = errors.New("journal line currency does not match the entry currency")
)

// Entry types — only REVERSAL entries may reference reversal_of_entry_id.
const (
	EntryTypeInvoice    = "INVOICE"
	EntryTypePayment    = "PAYMENT"
	EntryTypeCreditNote = "CREDIT_NOTE"
	EntryTypeDebitNote  = "DEBIT_NOTE"
	EntryTypeRefund     = "REFUND"
	EntryTypeAdjustment = "ADJUSTMENT"
	EntryTypeSettlement = "SETTLEMENT"
	EntryTypeWriteOff   = "WRITE_OFF"
	EntryTypeReversal   = "REVERSAL"
)

var validEntryTypes = map[string]bool{
	EntryTypeInvoice: true, EntryTypePayment: true, EntryTypeCreditNote: true,
	EntryTypeDebitNote: true, EntryTypeRefund: true, EntryTypeAdjustment: true,
	EntryTypeSettlement: true, EntryTypeWriteOff: true, EntryTypeReversal: true,
}

// LedgerLine is one side of a double-entry journal — a debit or credit to a GL account.
// Amount is stored as integer minor units per ADR-011 (never float).
type LedgerLine struct {
	LedgerLineID        string
	JournalEntryID      string
	TenantID            string
	DataResidencyRegion string
	AccountCode         string
	AccountName         string
	// DebitCredit is "D" for debit or "C" for credit.
	DebitCredit      string
	AmountMinorUnits int64
	CurrencyCode     string
	TaxCategory      string
	Description      string
	PostedAt         time.Time
}

// JournalEntry is the double-entry ledger aggregate root.
// Class A — append-only. Corrections are made via REVERSAL entries, never by UPDATE.
// The double-entry invariant: TotalDebitMinorUnits == TotalCreditMinorUnits must hold.
type JournalEntry struct {
	JournalEntryID        string
	TenantID              string
	BrandID               string
	DataResidencyRegion   string
	JurisdictionCode      string
	EntryType             string
	SourceAggregateType   string
	SourceAggregateID     string
	TotalDebitMinorUnits  int64
	TotalCreditMinorUnits int64
	CurrencyCode          string
	Description           string
	ReversalOfEntryID     string
	PolicyVersionID       string
	EvidenceID            string
	LedgerPeriod          string
	CorrelationID         string
	CausationID           string
	PostedAt              time.Time
	Version               int
	CreatedBy             string
	Lines                 []*LedgerLine
}

type JournalPostedEvent struct {
	JournalEntryID      string    `json:"journal_entry_id"`
	TenantID            string    `json:"tenant_id"`
	BrandID             string    `json:"brand_id"`
	EntryType           string    `json:"entry_type"`
	SourceAggregateType string    `json:"source_aggregate_type"`
	SourceAggregateID   string    `json:"source_aggregate_id"`
	CurrencyCode        string    `json:"currency_code"`
	TotalMinorUnits     int64     `json:"total_minor_units"`
	LedgerPeriod        string    `json:"ledger_period"`
	CorrelationID       string    `json:"correlation_id"`
	PostedAt            time.Time `json:"posted_at"`
}

func (e *JournalEntry) Validate() error {
	if e.TenantID == "" {
		return ErrMissingTenantID
	}
	if e.SourceAggregateType == "" || e.SourceAggregateID == "" {
		return ErrMissingSourceAggregate
	}
	if e.CurrencyCode == "" {
		return ErrMissingCurrency
	}
	if !validEntryTypes[e.EntryType] {
		return ErrInvalidEntryType
	}
	if len(e.Lines) < 2 {
		return ErrEmptyLines
	}
	var totalDebit, totalCredit int64
	for _, l := range e.Lines {
		if l.AmountMinorUnits < 0 {
			return ErrNegativeAmount
		}
		if l.DebitCredit != "D" && l.DebitCredit != "C" {
			return ErrInvalidDebitCredit
		}
		// A journal entry is single-currency: every line must be denominated in
		// the entry's currency. Otherwise summing debits and credits across
		// currencies could "balance" numerically while being imbalanced within
		// each currency (e.g. 100 USD debit vs 100 EUR credit). Multi-currency
		// postings must be recorded as separate entries. An empty line currency
		// inherits the entry currency.
		if l.CurrencyCode != "" && l.CurrencyCode != e.CurrencyCode {
			return ErrLineCurrencyMismatch
		}
		if l.DebitCredit == "D" {
			totalDebit += l.AmountMinorUnits
		} else {
			totalCredit += l.AmountMinorUnits
		}
	}
	if totalDebit != totalCredit {
		return ErrImbalancedEntry
	}
	e.TotalDebitMinorUnits = totalDebit
	e.TotalCreditMinorUnits = totalCredit
	return nil
}

func (e *JournalEntry) Post(
	id, tenantID, brandID, dataResidencyRegion, jurisdictionCode,
	entryType, sourceAggregateType, sourceAggregateID,
	currencyCode, description, policyVersionID, ledgerPeriod,
	correlationID, causationID, createdBy string,
	lines []*LedgerLine,
) (*JournalPostedEvent, error) {
	e.JournalEntryID = id
	e.TenantID = tenantID
	e.BrandID = brandID
	e.DataResidencyRegion = dataResidencyRegion
	e.JurisdictionCode = jurisdictionCode
	e.EntryType = entryType
	e.SourceAggregateType = sourceAggregateType
	e.SourceAggregateID = sourceAggregateID
	e.CurrencyCode = currencyCode
	e.Description = description
	e.PolicyVersionID = policyVersionID
	e.LedgerPeriod = ledgerPeriod
	e.CorrelationID = correlationID
	e.CausationID = causationID
	e.CreatedBy = createdBy
	e.Lines = lines
	e.Version = 1
	e.PostedAt = time.Now().UTC()

	if err := e.Validate(); err != nil {
		return nil, err
	}

	for i, l := range e.Lines {
		l.TenantID = tenantID
		l.DataResidencyRegion = dataResidencyRegion
		l.PostedAt = e.PostedAt
		// Persist the resolved currency: a line that inherited the entry currency
		// (empty above, accepted by Validate) is stamped explicitly so downstream
		// readers never see a blank line currency.
		if l.CurrencyCode == "" {
			l.CurrencyCode = e.CurrencyCode
		}
		e.Lines[i] = l
	}

	return &JournalPostedEvent{
		JournalEntryID:      e.JournalEntryID,
		TenantID:            e.TenantID,
		BrandID:             e.BrandID,
		EntryType:           e.EntryType,
		SourceAggregateType: e.SourceAggregateType,
		SourceAggregateID:   e.SourceAggregateID,
		CurrencyCode:        e.CurrencyCode,
		TotalMinorUnits:     e.TotalDebitMinorUnits,
		LedgerPeriod:        e.LedgerPeriod,
		CorrelationID:       e.CorrelationID,
		PostedAt:            e.PostedAt,
	}, nil
}

// PostReversal creates a new REVERSAL entry that mirrors the original with swapped D/C sides.
// The original entry is never mutated (Class A — append-only invariant).
func PostReversal(
	original *JournalEntry,
	newID, correlationID, causationID, createdBy string,
) (*JournalEntry, *JournalPostedEvent, error) {
	reversalLines := make([]*LedgerLine, len(original.Lines))
	for i, l := range original.Lines {
		side := "C"
		if l.DebitCredit == "C" {
			side = "D"
		}
		reversalLines[i] = &LedgerLine{
			TenantID:            l.TenantID,
			DataResidencyRegion: l.DataResidencyRegion,
			AccountCode:         l.AccountCode,
			AccountName:         l.AccountName,
			DebitCredit:         side,
			AmountMinorUnits:    l.AmountMinorUnits,
			CurrencyCode:        l.CurrencyCode,
			TaxCategory:         l.TaxCategory,
			Description:         "Reversal of: " + l.Description,
		}
	}

	rev := &JournalEntry{
		ReversalOfEntryID: original.JournalEntryID,
	}
	event, err := rev.Post(
		newID,
		original.TenantID, original.BrandID,
		original.DataResidencyRegion, original.JurisdictionCode,
		EntryTypeReversal,
		original.SourceAggregateType, original.SourceAggregateID,
		original.CurrencyCode,
		"Reversal of journal entry "+original.JournalEntryID,
		original.PolicyVersionID, original.LedgerPeriod,
		correlationID, causationID, createdBy,
		reversalLines,
	)
	if err != nil {
		return nil, nil, err
	}
	return rev, event, nil
}
