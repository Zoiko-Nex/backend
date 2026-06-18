// Package provider defines the payment-provider port — the boundary between the
// Payments domain and external payment gateways (Stripe, Adyen, MTN MoMo, …).
//
// Architecture rule (ai-build-contract §7): business domains MUST NOT call
// third-party providers directly. All provider traffic crosses the Integration
// & Ecosystem adapter boundary. This package is the pure port; the concrete
// adapter that speaks to integration-ecosystem lives in internal/adapter/provider.
//
// PCI boundary: only tokenised references ever cross this port. Raw PAN / CVV /
// track data are NEVER represented here (ai-build-contract §9, migration note).
package provider

import (
	"context"
	"errors"
)

// ErrProviderUnavailable is returned when the provider/adapter cannot be reached.
var ErrProviderUnavailable = errors.New("payment provider unavailable")

// AuthorizeRequest is the normalised authorization ask sent across the adapter
// boundary. Amounts are exact integer minor units (ZN-ADR-011).
type AuthorizeRequest struct {
	PaymentIntentID    string
	PaymentRail        string // CARD, ACH, DIRECT_DEBIT, MOBILE_MONEY, WALLET, WIRE, MANUAL
	ProviderName       string // STRIPE, ADYEN, MTN_MOMO, …
	PaymentMethodToken string // tokenised reference only — never raw card data
	AmountMinorUnits   int64
	CurrencyCode       string
	IdempotencyKey     string
	CorrelationID      string
}

// AuthorizeResult is the normalised provider response. Async rails (mobile
// money, ACH, direct debit) return Pending=true and confirm later via webhook.
type AuthorizeResult struct {
	Approved          bool
	Pending           bool   // async rail: outcome arrives via webhook reconciliation
	ProviderPaymentID string // provider's charge / payment id
	DeclineCode       string // populated when Approved=false
	DeclineReason     string
	// Simulated is true when no real integration adapter was wired and the dev
	// gateway synthesised the result. Revenue Assurance treats these as
	// un-reconciled until a real provider settlement confirms them.
	Simulated bool
}

// CaptureRequest captures a previously authorised amount (full or partial).
type CaptureRequest struct {
	PaymentIntentID   string
	ProviderName      string
	ProviderPaymentID string
	AmountMinorUnits  int64
	CurrencyCode      string
	IdempotencyKey    string
	CorrelationID     string
}

// CaptureResult is the normalised capture response.
type CaptureResult struct {
	Captured          bool
	Pending           bool
	ProviderPaymentID string
	FailureReason     string
	Simulated         bool
}

// RefundRequest reverses a captured amount (full or partial).
type RefundRequest struct {
	PaymentIntentID   string
	RefundID          string
	ProviderName      string
	ProviderPaymentID string
	AmountMinorUnits  int64
	CurrencyCode      string
	ReasonCode        string
	IdempotencyKey    string
	CorrelationID     string
}

// RefundResult is the normalised refund response.
type RefundResult struct {
	Accepted         bool
	Pending          bool
	ProviderRefundID string
	FailureReason    string
	Simulated        bool
}

// Gateway is the port the usecase layer depends on. The production
// implementation forwards to integration-ecosystem; the dev implementation
// synthesises deterministic results (Simulated=true).
type Gateway interface {
	Authorize(ctx context.Context, req AuthorizeRequest) (AuthorizeResult, error)
	Capture(ctx context.Context, req CaptureRequest) (CaptureResult, error)
	Refund(ctx context.Context, req RefundRequest) (RefundResult, error)
}
