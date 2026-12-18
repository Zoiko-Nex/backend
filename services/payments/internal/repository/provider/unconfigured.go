// Package provider contains adapters that implement the payments domain's
// provider.Gateway port.
//
// The real adapter forwards normalised requests to integration-ecosystem,
// which owns the Stripe/Adyen/MoMo connectors (ai-build-contract section 7).
// Until that adapter is built, the service runs with UnconfiguredGateway.
package provider

import (
	"context"

	domain "zoikonex/payments/internal/domain/provider"
)

// UnconfiguredGateway is wired when no real provider adapter is configured.
// It never approves, captures or refunds anything: every call returns
// domain.ErrGatewayNotConfigured, so the request is refused with a clear error
// and no payment state changes. This keeps the service bootable (health checks
// pass, reads and webhooks keep working) while money movement fails closed.
type UnconfiguredGateway struct{}

// NewUnconfiguredGateway returns the fail-closed gateway.
func NewUnconfiguredGateway() UnconfiguredGateway { return UnconfiguredGateway{} }

func (UnconfiguredGateway) Authorize(context.Context, domain.AuthorizeRequest) (domain.AuthorizeResult, error) {
	return domain.AuthorizeResult{}, domain.ErrGatewayNotConfigured
}

func (UnconfiguredGateway) Capture(context.Context, domain.CaptureRequest) (domain.CaptureResult, error) {
	return domain.CaptureResult{}, domain.ErrGatewayNotConfigured
}

func (UnconfiguredGateway) Refund(context.Context, domain.RefundRequest) (domain.RefundResult, error) {
	return domain.RefundResult{}, domain.ErrGatewayNotConfigured
}

// Configured reports that no provider is connected (domain.Availability).
func (UnconfiguredGateway) Configured() bool { return false }

// The refund usecase refuses before reserving only if the wired gateway
// reports its availability, so this must keep compiling.
var (
	_ domain.Gateway      = UnconfiguredGateway{}
	_ domain.Availability = UnconfiguredGateway{}
)
