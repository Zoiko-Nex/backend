package dto

import (
	"time"
)

// PaymentIntentResponse is the hardened public representation of a payment intent.
// Follows ZN-ADR-018: internal audit trails (Class A IDs) are physically absent.
type PaymentIntentResponse struct {
	ID           string `json:"payment_intent_id"`
	Status       string `json:"status"`
	PaymentRail  string `json:"payment_rail"`
	ProviderName string `json:"provider_name"`
	// Simulated is true when no real provider handled this payment.
	Simulated bool `json:"simulated"`

	// Amount Minor Units (ZN-ADR-011)
	AmountMinorUnits int64  `json:"amount_minor_units"`
	CurrencyCode     string `json:"currency_code"`

	// Optional Settlement Data
	SettledAmountMinorUnits *int64  `json:"settled_amount_minor_units,omitempty"`
	SettledCurrencyCode     *string `json:"settled_currency_code,omitempty"`
	FX                      *FXDTO  `json:"fx,omitempty"`

	// Relationship Context
	InvoiceID  string `json:"invoice_id,omitempty"`
	AccountID  string `json:"account_id"`
	CustomerID string `json:"customer_id"`

	// Conditional / Regulatory Fields (Jurisdiction-Aware)
	PaymentMethodToken *string `json:"payment_method_token,omitempty"`
	ProviderPaymentID  *string `json:"provider_payment_id,omitempty"`

	// Operational Timestamps
	AuthorisedAt  *time.Time `json:"authorised_at,omitempty"`
	CapturedAt    *time.Time `json:"captured_at,omitempty"`
	SettledAt     *time.Time `json:"settled_at,omitempty"`
	FailedAt      *time.Time `json:"failed_at,omitempty"`
	FailureReason *string    `json:"failure_reason,omitempty"`

	Version   int       `json:"version"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// FXDTO represents the display-only currency snapshot.
type FXDTO struct {
	RateID         string     `json:"fx_rate_id,omitempty"`
	RateSource     string     `json:"fx_rate_source,omitempty"`
	RateTimestamp  *time.Time `json:"fx_rate_timestamp,omitempty"`
	BaseCurrency   string     `json:"fx_base_currency,omitempty"`
	TargetCurrency string     `json:"fx_target_currency,omitempty"`
	RateValue      string     `json:"fx_rate_value,omitempty"`
}

// PaymentDashboardResponse encapsulates technical operational metrics.
type PaymentDashboardResponse struct {
	TotalCreated   int64 `json:"total_created"`
	TotalCaptured  int64 `json:"total_captured"`
	TotalFailed    int64 `json:"total_failed"`
	ProcessingRate int   `json:"processing_rate_pct"`
	// Payments the removed simulated gateway handled; no money moved. Not
	// included in the totals above.
	TotalSimulated int64 `json:"total_simulated"`
}
