package dto

import "time"

// InvoiceResponse represents the lean, external view of an invoice.
// ADR-011: all amounts preserved in integer minor units.
type InvoiceResponse struct {
	ID                    string     `json:"id"`
	InvoiceNumber         string     `json:"invoice_number"`
	Status                string     `json:"status"`
	AccountID             string     `json:"account_id"`
	CustomerID            string     `json:"customer_id"`
	CurrencyCode          string     `json:"currency_code"`
	SubtotalMinorUnits    int64      `json:"subtotal_minor_units"`
	TaxAmountMinorUnits   int64      `json:"tax_amount_minor_units"`
	TotalMinorUnits       int64      `json:"total_minor_units"`
	
	// Temporal data - mapped as points for omitempty
	IssueDate             *time.Time `json:"issue_date,omitempty"`
	DueDate               *time.Time `json:"due_date,omitempty"`
	IssuedAt              *time.Time `json:"issued_at,omitempty"`
	PaymentStatus         string     `json:"payment_status,omitempty"`
	ClosedAt              *time.Time `json:"closed_at,omitempty"`

	// FX data - omitted if domestic
	FXBaseCurrency        *string   `json:"fx_base_currency,omitempty"`
	FXTargetCurrency      *string   `json:"fx_target_currency,omitempty"`
	FXRateValue           *string   `json:"fx_rate_value,omitempty"`
	FXRateTimestamp       *time.Time `json:"fx_rate_timestamp,omitempty"`

	// Localisation
	LanguageCode          string    `json:"language_code"`
}

// LineItemResponse represents a commercial entry on an invoice.
type LineItemResponse struct {
	ID                    string  `json:"id"`
	ProductID             string  `json:"product_id"`
	Description           string  `json:"description"`
	Quantity              float64 `json:"quantity"`
	QuantityUnit          string  `json:"quantity_unit"`
	LineAmountMinorUnits  int64   `json:"line_amount_minor_units"`
	TaxAmountMinorUnits   int64   `json:"tax_amount_minor_units"`
	TotalAmountMinorUnits int64   `json:"total_amount_minor_units"`
	LineKind              string  `json:"line_kind,omitempty"`
	SubscriptionID        string  `json:"subscription_id,omitempty"`
	PeriodStart           *time.Time `json:"period_start,omitempty"`
	PeriodEnd             *time.Time `json:"period_end,omitempty"`
}

// BillCycleResponse represents a billing period lifecycle.
type BillCycleResponse struct {
	ID               string    `json:"id"`
	Status           string    `json:"status"`
	CycleType        string    `json:"cycle_type"`
	JurisdictionCode string    `json:"jurisdiction_code"`
	StartAt          time.Time `json:"start_at"`
	EndAt            time.Time `json:"end_at"`
}

// CorrectionNoteResponse represents a credit or debit note.
type CorrectionNoteResponse struct {
	ID                string    `json:"id"`
	NoteNumber        string    `json:"note_number"`
	InvoiceID         string    `json:"invoice_id"`
	Status            string    `json:"status"`
	ReasonCode        string    `json:"reason_code"`
	ReasonDescription *string   `json:"reason_description,omitempty"`
	AmountMinorUnits  int64     `json:"amount_minor_units"`
	CurrencyCode      string    `json:"currency_code"`
	IssuedAt          time.Time `json:"issued_at"`
}

// ErrorResponse follows the Tier-1 ZN-STD-002 envelope.
type ErrorResponse struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	TraceRef  string `json:"trace_ref,omitempty"`
	Retryable bool   `json:"retryable"`
}
