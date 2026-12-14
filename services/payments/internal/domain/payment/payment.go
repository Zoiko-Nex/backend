// Package payment is the Payments domain (ZoikoNex Domain 10). It owns payment
// intents, authorization, capture, refund, settlement, and rail-specific state.
//
// Class A (financial truth): a payment intent becomes immutable once CAPTURED.
// After that, the only legal mutations are governed forward transitions
// (SETTLED, REFUNDED) recorded through the usecase + outbox — never a silent
// edit (ai-build-contract §10).
//
// PCI boundary: this aggregate stores tokenised references only. Raw card data
// is NEVER held here.
package payment

import (
	"errors"
	"time"
)

// ─── Validation / state errors ──────────────────────────────────────────────

var (
	ErrMissingTenantID   = errors.New("tenant ID is required")
	ErrMissingAccount    = errors.New("account_id is required")
	ErrMissingCustomer   = errors.New("customer_id is required")
	ErrMissingIdempotacy = errors.New("idempotency_key is required")
	ErrInvalidRail       = errors.New("payment_rail is not supported")
	ErrMissingProvider   = errors.New("provider_name is required")
	ErrMissingCurrency   = errors.New("currency_code is required")
	ErrNonPositiveAmount = errors.New("amount_minor_units must be greater than zero")
	ErrCurrencyMismatch  = errors.New("currency_code does not match the payment intent currency")

	ErrNotFound          = errors.New("payment intent not found")
	ErrIllegalTransition = errors.New("illegal payment state transition")
	ErrAmountExceeds     = errors.New("amount exceeds the captured amount available")
	ErrImmutable         = errors.New("payment intent is immutable after capture; use a governed workflow")
)

// ─── Status constants — mirror the migration CHECK constraint ────────────────

const (
	StatusCreated    = "CREATED"
	StatusAuthorised = "AUTHORISED"
	StatusCaptured   = "CAPTURED"
	StatusSettled    = "SETTLED"
	StatusRefunded   = "REFUNDED"
	StatusFailed     = "FAILED"
	StatusVoided     = "VOIDED"
)

// immutableAfter marks the status at which the aggregate becomes Class A.
const immutableAfter = StatusCaptured

// Supported payment rails — mirror the migration CHECK constraint.
var supportedRails = map[string]struct{}{
	"CARD":         {},
	"ACH":          {},
	"DIRECT_DEBIT": {},
	"MOBILE_MONEY": {},
	"WALLET":       {},
	"WIRE":         {},
	"MANUAL":       {},
}

// asyncRails confirm their outcome out-of-band via webhook reconciliation.
var asyncRails = map[string]struct{}{
	"ACH":          {},
	"DIRECT_DEBIT": {},
	"MOBILE_MONEY": {},
	"WIRE":         {},
}

// IsAsyncRail reports whether the rail confirms via webhook rather than inline.
func IsAsyncRail(rail string) bool {
	_, ok := asyncRails[rail]
	return ok
}

// ─── FX snapshot (ZN-ADR-011 §6) ─────────────────────────────────────────────

// FXSnapshot is populated only when settlement currency differs from billing
// currency. The rate is stored for audit/reconstruction; arithmetic stays in
// minor units.
type FXSnapshot struct {
	RateID         string    `json:"fx_rate_id,omitempty"`
	RateSource     string    `json:"fx_rate_source,omitempty"`
	RateTimestamp  time.Time `json:"fx_rate_timestamp,omitempty"`
	BaseCurrency   string    `json:"fx_base_currency,omitempty"`
	TargetCurrency string    `json:"fx_target_currency,omitempty"`
	RateValue      string    `json:"fx_rate_value,omitempty"` // decimal string — display only
}

// ─── PaymentIntent aggregate ─────────────────────────────────────────────────

type PaymentIntent struct {
	ID                  string `json:"payment_intent_id"`
	TenantID            string `json:"tenant_id"`
	BrandID             string `json:"brand_id"`
	DataResidencyRegion string `json:"data_residency_region"`
	JurisdictionCode    string `json:"jurisdiction_code,omitempty"`

	InvoiceID  string `json:"invoice_id,omitempty"`
	AccountID  string `json:"account_id"`
	CustomerID string `json:"customer_id"`

	PaymentRail  string `json:"payment_rail"`
	ProviderName string `json:"provider_name"`

	Status string `json:"status"`

	AmountMinorUnits        int64  `json:"amount_minor_units"`
	CurrencyCode            string `json:"currency_code"`
	SettledAmountMinorUnits int64  `json:"settled_amount_minor_units,omitempty"`
	SettledCurrencyCode     string `json:"settled_currency_code,omitempty"`

	FX *FXSnapshot `json:"fx,omitempty"`

	// PCI: tokenised reference only.
	PaymentMethodToken string `json:"payment_method_token,omitempty"`
	ProviderPaymentID  string `json:"provider_payment_id,omitempty"`
	// Simulated is true when the result came from the dev SimulatedGateway,
	// not a real provider. Such a payment never moved real money.
	Simulated bool `json:"simulated"`

	IdempotencyKey string `json:"idempotency_key"`

	ImmutableAfterStatus string `json:"immutable_after_status"`
	EvidenceID           string `json:"evidence_id,omitempty"`
	LedgerEntryID        string `json:"ledger_entry_id,omitempty"`

	AuthorisedAt  *time.Time `json:"authorised_at,omitempty"`
	CapturedAt    *time.Time `json:"captured_at,omitempty"`
	SettledAt     *time.Time `json:"settled_at,omitempty"`
	FailedAt      *time.Time `json:"failed_at,omitempty"`
	FailureReason string     `json:"failure_reason,omitempty"`

	CorrelationID string `json:"correlation_id,omitempty"`
	CausationID   string `json:"causation_id,omitempty"`
	TraceID       string `json:"trace_id,omitempty"`

	Version   int       `json:"version"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// NewIntent constructs a validated PaymentIntent in the CREATED state. It does
// not perform any I/O; persistence + outbox happen in the usecase transaction.
type NewIntentParams struct {
	ID                  string
	TenantID            string
	BrandID             string
	DataResidencyRegion string
	JurisdictionCode    string
	InvoiceID           string
	AccountID           string
	CustomerID          string
	PaymentRail         string
	ProviderName        string
	AmountMinorUnits    int64
	CurrencyCode        string
	PaymentMethodToken  string
	IdempotencyKey      string
	CorrelationID       string
	CausationID         string
	TraceID             string
}

func NewIntent(p NewIntentParams) (*PaymentIntent, error) {
	if p.TenantID == "" {
		return nil, ErrMissingTenantID
	}
	if p.AccountID == "" {
		return nil, ErrMissingAccount
	}
	if p.CustomerID == "" {
		return nil, ErrMissingCustomer
	}
	if p.IdempotencyKey == "" {
		return nil, ErrMissingIdempotacy
	}
	if _, ok := supportedRails[p.PaymentRail]; !ok {
		return nil, ErrInvalidRail
	}
	if p.ProviderName == "" {
		return nil, ErrMissingProvider
	}
	if p.CurrencyCode == "" {
		return nil, ErrMissingCurrency
	}
	if p.AmountMinorUnits <= 0 {
		return nil, ErrNonPositiveAmount
	}

	region := p.DataResidencyRegion
	if region == "" {
		region = "us-east-1"
	}
	now := time.Now().UTC()
	return &PaymentIntent{
		ID:                   p.ID,
		TenantID:             p.TenantID,
		BrandID:              p.BrandID,
		DataResidencyRegion:  region,
		JurisdictionCode:     p.JurisdictionCode,
		InvoiceID:            p.InvoiceID,
		AccountID:            p.AccountID,
		CustomerID:           p.CustomerID,
		PaymentRail:          p.PaymentRail,
		ProviderName:         p.ProviderName,
		Status:               StatusCreated,
		AmountMinorUnits:     p.AmountMinorUnits,
		CurrencyCode:         p.CurrencyCode,
		PaymentMethodToken:   p.PaymentMethodToken,
		IdempotencyKey:       p.IdempotencyKey,
		ImmutableAfterStatus: immutableAfter,
		CorrelationID:        p.CorrelationID,
		CausationID:          p.CausationID,
		TraceID:              p.TraceID,
		Version:              1,
		CreatedAt:            now,
		UpdatedAt:            now,
	}, nil
}

// IsImmutable reports whether the aggregate has crossed the Class A boundary.
func (pi *PaymentIntent) IsImmutable() bool {
	switch pi.Status {
	case StatusCaptured, StatusSettled, StatusRefunded:
		return true
	default:
		return false
	}
}

// ─── State machine ───────────────────────────────────────────────────────────
//
//	CREATED ──authorise──▶ AUTHORISED ──capture──▶ CAPTURED ──settle──▶ SETTLED
//	   │                       │                       │                   │
//	   ├──void──▶ VOIDED ◀─────┤                       └────refund────▶ REFUNDED
//	   │                       │                                           ▲
//	   └──fail──▶ FAILED ◀─────┴───────────────────────────────────────────┘
//                                          (SETTLED ──refund──▶ REFUNDED)

// Authorise moves CREATED → AUTHORISED after the provider approves.
func (pi *PaymentIntent) Authorise(providerPaymentID string, at time.Time) error {
	if pi.Status != StatusCreated {
		return ErrIllegalTransition
	}
	pi.Status = StatusAuthorised
	if providerPaymentID != "" {
		pi.ProviderPaymentID = providerPaymentID
	}
	pi.AuthorisedAt = ptr(at.UTC())
	pi.touch()
	return nil
}

// MarkAuthorisationPending records the provider reference for an async rail
// while the intent stays CREATED, awaiting the provider's webhook. Bumps the
// version so the optimistic-locked Update succeeds.
func (pi *PaymentIntent) MarkAuthorisationPending(providerPaymentID string) error {
	if pi.Status != StatusCreated {
		return ErrIllegalTransition
	}
	if providerPaymentID != "" {
		pi.ProviderPaymentID = providerPaymentID
	}
	pi.touch()
	return nil
}

// Capture moves AUTHORISED → CAPTURED. Crosses the Class A immutability line.
func (pi *PaymentIntent) Capture(providerPaymentID string, at time.Time) error {
	if pi.Status != StatusAuthorised {
		return ErrIllegalTransition
	}
	pi.Status = StatusCaptured
	if providerPaymentID != "" {
		pi.ProviderPaymentID = providerPaymentID
	}
	pi.CapturedAt = ptr(at.UTC())
	pi.touch()
	return nil
}

// Settle moves CAPTURED → SETTLED once funds clear. Optionally records the
// settled amount/currency and an FX snapshot when cross-currency.
func (pi *PaymentIntent) Settle(settledMinor int64, settledCurrency string, fx *FXSnapshot, at time.Time) error {
	if pi.Status != StatusCaptured {
		return ErrIllegalTransition
	}
	pi.Status = StatusSettled
	if settledMinor > 0 {
		pi.SettledAmountMinorUnits = settledMinor
		pi.SettledCurrencyCode = settledCurrency
	}
	if fx != nil {
		pi.FX = fx
	}
	pi.SettledAt = ptr(at.UTC())
	pi.touch()
	return nil
}

// MarkRefunded moves CAPTURED/SETTLED → REFUNDED once the full captured amount
// has been refunded. Partial refunds leave the status unchanged.
func (pi *PaymentIntent) MarkRefunded(at time.Time) error {
	if pi.Status != StatusCaptured && pi.Status != StatusSettled {
		return ErrIllegalTransition
	}
	pi.Status = StatusRefunded
	pi.touch()
	return nil
}

// Void moves CREATED/AUTHORISED → VOIDED (cancellation before funds are taken).
func (pi *PaymentIntent) Void(reason string, at time.Time) error {
	if pi.Status != StatusCreated && pi.Status != StatusAuthorised {
		return ErrIllegalTransition
	}
	pi.Status = StatusVoided
	pi.FailureReason = reason
	pi.touch()
	return nil
}

// Fail moves CREATED/AUTHORISED → FAILED (provider decline / error).
func (pi *PaymentIntent) Fail(reason string, at time.Time) error {
	if pi.Status != StatusCreated && pi.Status != StatusAuthorised {
		return ErrIllegalTransition
	}
	pi.Status = StatusFailed
	pi.FailureReason = reason
	pi.FailedAt = ptr(at.UTC())
	pi.touch()
	return nil
}

func (pi *PaymentIntent) touch() {
	pi.Version++
	pi.UpdatedAt = time.Now().UTC()
}

func ptr(t time.Time) *time.Time { return &t }
