package activation

import (
	"context"
	"errors"
	"testing"
	"time"

	domain "zoikonex/order-management-provisioning/internal/domain/activation"
)

// Issue #226: DXT0001 and DXT0002 (DriverX Voice Boost internal SKUs) are
// never sent to the provider as a plan or billing reference, however they got
// onto a route or an activation.

func TestRouteWithManualDXTReferenceIsRefused(t *testing.T) {
	for _, tc := range []struct{ plan, billing string }{
		{"DXT0001", ""}, {"", "DXT0002"}, {"dxt0002", ""}, {"", " Dxt0001 "},
	} {
		forBothBrands(t, func(t *testing.T, h *harness, b brand) {
			h.stock(b, 1, "ESIM")
			pol := h.routes.policies[b.tenant+"|"+b.brand+"|"+b.product]
			if tc.plan != "" {
				pol.PlanReference = tc.plan
			}
			if tc.billing != "" {
				pol.BillingReference = tc.billing
			}
			_, _, err := h.uc.Submit(context.Background(), request(b, "web-dxt-1"))
			if !errors.Is(err, domain.ErrPlanMapping) {
				t.Fatalf("plan=%q billing=%q: err = %v, want ErrPlanMapping", tc.plan, tc.billing, err)
			}
			if h.repo.creates != 0 || h.gw.activates != 0 || len(h.orders.status) != 0 {
				t.Fatal("a refused route must create nothing and send nothing")
			}
		})
	}
}

// An activation already holding a DXT reference (accepted before this check,
// or written around it) fails at send without reaching the gateway, and its
// SIM goes back to verified stock.
func TestStoredActivationWithDXTReferenceIsNeverSent(t *testing.T) {
	for _, field := range []string{"plan", "billing"} {
		forBothBrands(t, func(t *testing.T, h *harness, b brand) {
			h.stock(b, 1, "ESIM")
			h.gw.refuseDown = true
			a := mustSubmit(t, h, request(b, "web-dxt-2"))
			h.gw.refuseDown = false
			stored := h.repo.activations[a.ActivationID]
			if field == "plan" {
				stored.PlanReference = "DXT0001"
			} else {
				stored.BillingReference = "dxt0002"
			}
			before := h.gw.activates
			h.tick(time.Minute)
			cur := current(t, h, a)
			if cur.Status != domain.StatusFailed || cur.FailureCode != domain.FailurePlanMappingInvalid {
				t.Fatalf("%s: status = %s/%s, want FAILED/%s", field, cur.Status, cur.FailureCode, domain.FailurePlanMappingInvalid)
			}
			if h.gw.activates != before || h.gw.sends != 0 {
				t.Fatalf("%s: gateway called %d more times, %d sends", field, h.gw.activates-before, h.gw.sends)
			}
			if s := h.repo.sim(cur.SIMID); s.status != "INVENTORY" || s.verification != domain.SIMVerified {
				t.Fatalf("%s: SIM = %s/%s, want back in verified stock", field, s.status, s.verification)
			}
		})
	}
}
