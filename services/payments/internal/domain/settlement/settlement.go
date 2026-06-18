// Package settlement owns settlement records (payments.settlement_records,
// Class A): the provider-confirmed clearing of a captured payment, including
// gross, fee, and net amounts. Settlement is the boundary where Payments hands
// the money trace to Finance Fabric & Ledger and Partner Settlement.
package settlement

import (
	"errors"
	"time"
)

var (
	ErrMissingIntent   = errors.New("payment_intent_id is required")
	ErrMissingProvider = errors.New("provider_name is required")
	ErrMissingCurrency = errors.New("currency_code is required")
	ErrNegativeAmount  = errors.New("settlement amounts must not be negative")
	ErrNetMismatch     = errors.New("net_amount must equal gross_amount minus fee_amount")
	ErrFXRateRequired  = errors.New("fx rate (id and value) is required for cross-currency settlement")
	ErrNotFound        = errors.New("settlement record not found")
)

// Settlement is one immutable settlement record.
type Settlement struct {
	ID                  string `json:"settlement_id"`
	PaymentIntentID     string `json:"payment_intent_id"`
	TenantID            string `json:"tenant_id"`
	DataResidencyRegion string `json:"data_residency_region"`

	ProviderName      string `json:"provider_name"`
	SettlementBatchID string `json:"settlement_batch_id,omitempty"`
	SettlementFileRef string `json:"settlement_file_ref,omitempty"`

	GrossAmountMinor int64  `json:"gross_amount_minor_units"`
	FeeAmountMinor   int64  `json:"fee_amount_minor_units"`
	NetAmountMinor   int64  `json:"net_amount_minor_units"`
	CurrencyCode     string `json:"currency_code"`

	SettledAt     time.Time `json:"settled_at"`
	EvidenceID    string    `json:"evidence_id,omitempty"`
	CorrelationID string    `json:"correlation_id,omitempty"`
}

type NewSettlementParams struct {
	ID                  string
	PaymentIntentID     string
	TenantID            string
	DataResidencyRegion string
	ProviderName        string
	SettlementBatchID   string
	SettlementFileRef   string
	GrossAmountMinor    int64
	FeeAmountMinor      int64
	CurrencyCode        string
	SettledAt           time.Time
	CorrelationID       string
}

// New constructs a validated Settlement. Net = gross − fee (exact integer math,
// ZN-ADR-011).
func New(p NewSettlementParams) (*Settlement, error) {
	if p.PaymentIntentID == "" {
		return nil, ErrMissingIntent
	}
	if p.ProviderName == "" {
		return nil, ErrMissingProvider
	}
	if p.CurrencyCode == "" {
		return nil, ErrMissingCurrency
	}
	if p.GrossAmountMinor < 0 || p.FeeAmountMinor < 0 {
		return nil, ErrNegativeAmount
	}
	region := p.DataResidencyRegion
	if region == "" {
		region = "us-east-1"
	}
	settledAt := p.SettledAt
	if settledAt.IsZero() {
		settledAt = time.Now().UTC()
	}
	return &Settlement{
		ID:                  p.ID,
		PaymentIntentID:     p.PaymentIntentID,
		TenantID:            p.TenantID,
		DataResidencyRegion: region,
		ProviderName:        p.ProviderName,
		SettlementBatchID:   p.SettlementBatchID,
		SettlementFileRef:   p.SettlementFileRef,
		GrossAmountMinor:    p.GrossAmountMinor,
		FeeAmountMinor:      p.FeeAmountMinor,
		NetAmountMinor:      p.GrossAmountMinor - p.FeeAmountMinor,
		CurrencyCode:        p.CurrencyCode,
		SettledAt:           settledAt.UTC(),
		CorrelationID:       p.CorrelationID,
	}, nil
}
