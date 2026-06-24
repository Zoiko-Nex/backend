package dto

import "time"

type DunningCaseResponse struct {
	ID                      string     `json:"id"`
	InvoiceID               string     `json:"invoice_id"`
	CustomerID              string     `json:"customer_id"`
	AccountID               string     `json:"account_id"`
	OverdueAmountMinorUnits int64      `json:"overdue_amount_minor_units"`
	CurrencyCode            string     `json:"currency_code"`
	Status                  string     `json:"status"`
	RetryCount              int        `json:"retry_count"`
	LastRetryAt             *time.Time `json:"last_retry_at,omitempty"`
	GracePeriodEndsAt       *time.Time `json:"grace_period_ends_at,omitempty"`
	RestrictedAt            *time.Time `json:"restricted_at,omitempty"`
	SuspendedAt             *time.Time `json:"suspended_at,omitempty"`
	CollectionsRef          string     `json:"collections_ref,omitempty"`
	ResolvedAt              *time.Time `json:"resolved_at,omitempty"`
	ResolutionReason        string     `json:"resolution_reason,omitempty"`
	CreatedAt               time.Time  `json:"created_at"`
	UpdatedAt               time.Time  `json:"updated_at"`
}

type DisputeResponse struct {
	ID                       string     `json:"id"`
	InvoiceID                string     `json:"invoice_id"`
	CustomerID               string     `json:"customer_id"`
	DunningCaseID            string     `json:"dunning_case_id,omitempty"`
	DisputeReason            string     `json:"dispute_reason"`
	Description              string     `json:"description,omitempty"`
	Status                   string     `json:"status"`
	DisputedAmountMinorUnits int64      `json:"disputed_amount_minor_units"`
	AdjustedAmountMinorUnits *int64     `json:"adjusted_amount_minor_units,omitempty"`
	CurrencyCode             string     `json:"currency_code"`
	ResolvedAt               *time.Time `json:"resolved_at,omitempty"`
	ClosedAt                 *time.Time `json:"closed_at,omitempty"`
	CreatedAt                time.Time  `json:"created_at"`
	UpdatedAt                time.Time  `json:"updated_at"`
}
