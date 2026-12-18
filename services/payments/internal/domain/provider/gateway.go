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

// ErrGatewayNotConfigured is returned when no real provider adapter is wired.
// It is a configuration state, not a transient outage: retrying will not help
// until an operator configures the integration-ecosystem adapter.
var ErrGatewayNotConfigured = errors.New("payment gateway not configured: no real payment provider is connected, so payments, captures and refunds are refused")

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
	// Simulated marks a result that did not come from a real provider. The
	// simulated gateway that produced these was removed (backend #107); the
	// field stays so payments recorded while it ran keep their simulated flag
	// and Revenue Assurance can still tell them apart from real settlements.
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
// implementation forwards to integration-ecosystem. There is no simulated
// implementation: when no adapter is configured, every call returns
// ErrGatewayNotConfigured.
type Gateway interface {
	Authorize(ctx context.Context, req AuthorizeRequest) (AuthorizeResult, error)
	Capture(ctx context.Context, req CaptureRequest) (CaptureResult, error)
	Refund(ctx context.Context, req RefundRequest) (RefundResult, error)
}

// Availability is implemented by a gateway that knows, before any call, that no
// provider is connected. A refund is not reserved against such a gateway, so a
// refusal leaves nothing behind and a retry with the same key works once a
// provider is configured.
type Availability interface {
	Configured() bool
}
