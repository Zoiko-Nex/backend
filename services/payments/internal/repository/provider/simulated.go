// Package provider contains adapters that implement the payments domain's
// provider.Gateway port.
//
// SimulatedGateway is the development stand-in for the Integration & Ecosystem
// adapter boundary (ai-build-contract §7). It performs NO external network
// calls. In production this is replaced by an adapter that forwards normalised
// requests to integration-ecosystem, which owns the real Stripe/Adyen/MoMo
// connectors. Every result is flagged Simulated=true so Revenue Assurance can
// distinguish dev-synthesised outcomes from real provider settlements.
package provider

import (
	"context"
	"strings"

	domain "zoikonex/payments/internal/domain/provider"
)

// SimulatedGateway deterministically approves payments unless the payment
// method token signals a decline (prefix "tok_decline"). Async rails return
// Pending=true to exercise the webhook reconciliation path.
type SimulatedGateway struct{}

func NewSimulatedGateway() *SimulatedGateway { return &SimulatedGateway{} }

func (g *SimulatedGateway) Authorize(ctx context.Context, req domain.AuthorizeRequest) (domain.AuthorizeResult, error) {
	if declineSignalled(req.PaymentMethodToken) {
		return domain.AuthorizeResult{
			Approved:      false,
			DeclineCode:   "card_declined",
			DeclineReason: "simulated decline (token signalled decline)",
			Simulated:     true,
		}, nil
	}
	// Async rails (ACH, MoMo, direct debit, wire) confirm later via webhook.
	if isAsyncRail(req.PaymentRail) {
		return domain.AuthorizeResult{
			Pending:           true,
			ProviderPaymentID: "sim_" + shortID(req.PaymentIntentID),
			Simulated:         true,
		}, nil
	}
	return domain.AuthorizeResult{
		Approved:          true,
		ProviderPaymentID: "sim_" + shortID(req.PaymentIntentID),
		Simulated:         true,
	}, nil
}

func (g *SimulatedGateway) Capture(ctx context.Context, req domain.CaptureRequest) (domain.CaptureResult, error) {
	return domain.CaptureResult{
		Captured:          true,
		ProviderPaymentID: req.ProviderPaymentID,
		Simulated:         true,
	}, nil
}

func (g *SimulatedGateway) Refund(ctx context.Context, req domain.RefundRequest) (domain.RefundResult, error) {
	return domain.RefundResult{
		Accepted:         true,
		ProviderRefundID: "simref_" + shortID(req.RefundID),
		Simulated:        true,
	}, nil
}

func declineSignalled(token string) bool {
	return strings.HasPrefix(strings.ToLower(token), "tok_decline")
}

func isAsyncRail(rail string) bool {
	switch rail {
	case "ACH", "DIRECT_DEBIT", "MOBILE_MONEY", "WIRE":
		return true
	default:
		return false
	}
}

func shortID(id string) string {
	id = strings.ReplaceAll(id, "-", "")
	if len(id) > 12 {
		return id[:12]
	}
	if id == "" {
		return "pending"
	}
	return id
}
