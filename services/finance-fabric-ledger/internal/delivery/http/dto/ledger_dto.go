package dto

import "time"

// JournalEntryResponse redlines internal audit identifiers and platform metadata.
type JournalEntryResponse struct {
	ID                    string               `json:"journal_entry_id"`
	EntryType             string               `json:"entry_type"`
	SourceAggregateType   string               `json:"source_aggregate_type"`
	SourceAggregateID     string               `json:"source_aggregate_id"`
	TotalDebitMinorUnits  int64                `json:"total_debit_minor_units"`
	TotalCreditMinorUnits int64                `json:"total_credit_minor_units"`
	CurrencyCode          string               `json:"currency_code"`
	Description           string               `json:"description,omitempty"`
	ReversalOfEntryID     string               `json:"reversal_of_entry_id,omitempty"`
	LedgerPeriod          string               `json:"ledger_period"`
	PostedAt              time.Time            `json:"posted_at"`
	Lines                 []LedgerLineResponse `json:"lines,omitempty"`
}

// LedgerLineResponse redlines internal residency and tenant metadata.
type LedgerLineResponse struct {
	ID               string    `json:"ledger_line_id"`
	JournalEntryID   string    `json:"journal_entry_id,omitempty"`
	AccountCode      string    `json:"account_code"`
	AccountName      string    `json:"account_name"`
	DebitCredit      string    `json:"debit_credit"`
	AmountMinorUnits int64     `json:"amount_minor_units"`
	CurrencyCode     string    `json:"currency_code"`
	TaxCategory      string    `json:"tax_category,omitempty"`
	Description      string    `json:"description,omitempty"`
	PostedAt         time.Time `json:"posted_at"`
}

// LedgerSummaryResponse provides an aggregated view for account reconciliation.
type LedgerSummaryResponse struct {
	AccountCode             string               `json:"account_code"`
	LedgerPeriod            string               `json:"ledger_period,omitempty"`
	TotalDebitMinorUnits   int64                `json:"total_debit_minor_units"`
	TotalCreditMinorUnits  int64                `json:"total_credit_minor_units"`
	NetMinorUnits          int64                `json:"net_minor_units"`
	Lines                   []LedgerLineResponse `json:"lines"`
	Count                  int                  `json:"count"`
}
