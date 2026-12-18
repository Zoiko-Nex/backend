package provider

import (
	"context"
	"errors"
	"testing"

	domain "zoikonex/payments/internal/domain/provider"
)

// With no real adapter, nothing may be approved, captured or refunded.
func TestUnconfiguredGatewayRefusesEverything(t *testing.T) {
	g := NewUnconfiguredGateway()
	ctx := context.Background()

	auth, err := g.Authorize(ctx, domain.AuthorizeRequest{PaymentIntentID: "pi_1"})
	if !errors.Is(err, domain.ErrGatewayNotConfigured) || auth.Approved || auth.Pending {
		t.Errorf("Authorize = %+v, %v; want refusal with ErrGatewayNotConfigured", auth, err)
	}
	capt, err := g.Capture(ctx, domain.CaptureRequest{PaymentIntentID: "pi_1"})
	if !errors.Is(err, domain.ErrGatewayNotConfigured) || capt.Captured || capt.Pending {
		t.Errorf("Capture = %+v, %v; want refusal with ErrGatewayNotConfigured", capt, err)
	}
	ref, err := g.Refund(ctx, domain.RefundRequest{RefundID: "rf_1"})
	if !errors.Is(err, domain.ErrGatewayNotConfigured) || ref.Accepted || ref.Pending {
		t.Errorf("Refund = %+v, %v; want refusal with ErrGatewayNotConfigured", ref, err)
	}
	var a domain.Availability = g
	if a.Configured() {
		t.Error("the unconfigured gateway must report that no provider is connected")
	}
}
