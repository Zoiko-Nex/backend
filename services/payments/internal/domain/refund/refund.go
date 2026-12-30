// Package refund owns the refund aggregate (payments.refunds, Class A). A refund
// reverses a captured payment, fully or partially. Refunds are idempotent on
// (tenant_id, idempotency_key) and never silently edit the original payment —
// the original intent transitions to REFUNDED only when fully refunded.
package refund

import (
	"errors"
	"time"
)

var (
	ErrMissingIntent     = errors.New("payment_intent_id is required")
	ErrMissingReason     = errors.New("reason_code is required")
	ErrMissingIdempotacy = errors.New("idempotency_key is required")
	ErrNonPositiveAmount = errors.New("refund_amount_minor_units must be greater than zero")
	ErrNotFound          = errors.New("refund not found")
	ErrIllegalTransition = errors.New("illegal refund state transition")
	// ErrRefundInProgress means another request is calling the provider for
	// this refund right now. The caller retries with the same idempotency key.
	ErrRefundInProgress = errors.New("refund is being sent to the provider by another request")
	// ErrBillPayment: this payment paid a bill, so its refund is decided in
	// billing, under the tenant's refund policy.
	ErrBillPayment = errors.New("this payment paid a bill: refund it from the bill, in billing-invoice")
	// ErrNotThisBill means billing named a bill this payment did not pay.
	ErrNotThisBill = errors.New("this payment did not pay that bill")
)

const (
	StatusPending    = "PENDING"
	StatusProcessing = "PROCESSING"
	StatusCompleted  = "COMPLETED"
	StatusFailed     = "FAILED"
)

// Refund is one immutable refund request against a captured payment intent.
type Refund struct {
	ID                  string `json:"refund_id"`
	PaymentIntentID     string `json:"payment_intent_id"`
	TenantID            string `json:"tenant_id"`
	DataResidencyRegion string `json:"data_residency_region"`

	RefundAmountMinor int64  `json:"refund_amount_minor_units"`
	CurrencyCode      string `json:"currency_code"`

	ReasonCode        string `json:"reason_code"`
	ReasonDescription string `json:"reason_description,omitempty"`
	ProviderRefundID  string `json:"provider_refund_id,omitempty"`
	// Simulated is true when the dev SimulatedGateway accepted the refund.
	Simulated bool `json:"simulated"`

	Status string `json:"status"`

	IdempotencyKey string `json:"idempotency_key"`
	EvidenceID     string `json:"evidence_id,omitempty"`
	CreditNoteID   string `json:"credit_note_id,omitempty"`

	CorrelationID string     `json:"correlation_id,omitempty"`
	RequestedAt   time.Time  `json:"requested_at"`
	CompletedAt   *time.Time `json:"completed_at,omitempty"`
	Version       int        `json:"version"`
}

type NewRefundParams struct {
	ID                  string
	PaymentIntentID     string
	TenantID            string
	DataResidencyRegion string
	RefundAmountMinor   int64
	CurrencyCode        string
	ReasonCode          string
	ReasonDescription   string
	IdempotencyKey      string
	CorrelationID       string
}

// New constructs a validated Refund in the PENDING state.
func New(p NewRefundParams) (*Refund, error) {
	if p.PaymentIntentID == "" {
		return nil, ErrMissingIntent
	}
	if p.ReasonCode == "" {
		return nil, ErrMissingReason
	}
	if p.IdempotencyKey == "" {
		return nil, ErrMissingIdempotacy
	}
	if p.RefundAmountMinor <= 0 {
		return nil, ErrNonPositiveAmount
	}
	region := p.DataResidencyRegion
	if region == "" {
		region = "us-east-1"
	}
	return &Refund{
		ID:                  p.ID,
		PaymentIntentID:     p.PaymentIntentID,
		TenantID:            p.TenantID,
		DataResidencyRegion: region,
		RefundAmountMinor:   p.RefundAmountMinor,
		CurrencyCode:        p.CurrencyCode,
		ReasonCode:          p.ReasonCode,
		ReasonDescription:   p.ReasonDescription,
		Status:              StatusPending,
		IdempotencyKey:      p.IdempotencyKey,
		CorrelationID:       p.CorrelationID,
		RequestedAt:         time.Now().UTC(),
		Version:             1,
	}, nil
}

// MarkProcessing moves PENDING → PROCESSING (async rail accepted the refund).
func (r *Refund) MarkProcessing(providerRefundID string) error {
	if r.Status != StatusPending {
		return ErrIllegalTransition
	}
	r.Status = StatusProcessing
	if providerRefundID != "" {
		r.ProviderRefundID = providerRefundID
	}
	r.Version++
	return nil
}

// MarkCompleted moves PENDING/PROCESSING → COMPLETED.
func (r *Refund) MarkCompleted(providerRefundID string, at time.Time) error {
	if r.Status != StatusPending && r.Status != StatusProcessing {
		return ErrIllegalTransition
	}
	r.Status = StatusCompleted
	if providerRefundID != "" {
		r.ProviderRefundID = providerRefundID
	}
	t := at.UTC()
	r.CompletedAt = &t
	r.Version++
	return nil
}

// MarkFailed moves PENDING/PROCESSING → FAILED.
func (r *Refund) MarkFailed(reason string) error {
	if r.Status != StatusPending && r.Status != StatusProcessing {
		return ErrIllegalTransition
	}
	r.Status = StatusFailed
	r.ReasonDescription = reason
	r.Version++
	return nil
}
