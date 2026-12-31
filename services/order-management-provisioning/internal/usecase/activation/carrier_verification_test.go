package activation

import (
	"context"
	"errors"
	"testing"
	"time"

	domain "zoikonex/order-management-provisioning/internal/domain/activation"
	"zoikonex/order-management-provisioning/internal/domain/order"
	"zoikonex/order-management-provisioning/internal/domain/provisioning"
)

// Issue #230: a new activation is accepted only for a product whose carrier
// codes the Product Catalogue holds as VERIFIED and the Integration
// Ecosystem's mappings resolve to; dispatch compares them again. Every value
// here is synthetic.

func assertNothingCreated(t *testing.T, h *harness) {
	t.Helper()
	if len(h.orders.status) != 0 || len(h.prov.status) != 0 || h.repo.creates != 0 || h.gw.sends != 0 || h.gw.activates != 0 {
		t.Fatalf("a refused submission wrote something: orders %d, provisioning %d, activations %d, sends %d, calls %d",
			len(h.orders.status), len(h.prov.status), h.repo.creates, h.gw.sends, h.gw.activates)
	}
	for _, s := range h.repo.sims {
		if s.status != "INVENTORY" || s.orderID != "" {
			t.Fatalf("SIM %s reserved by a refused submission: %s", s.id, s.status)
		}
	}
}

func TestSubmitStoresTheVerifiedSnapshotAndDispatchSendsIt(t *testing.T) {
	forBothBrands(t, func(t *testing.T, h *harness, b brand) {
		h.stock(b, 1, "ESIM")
		a := mustSubmit(t, h, request(b, "web-23001"))
		cur := current(t, h, a)
		want := h.carrier.codes[b.tenant+"|"+b.brand+"|"+b.product]
		if cur.CarrierVerification != domain.CarrierVerified || cur.ExpectedProviderPlan != want.CarrierCode ||
			cur.ExpectedProviderBillingCode != want.BillingCode || cur.CatalogueMappingFingerprint != want.MappingFingerprint {
			t.Fatalf("snapshot = %s %q %q %q", cur.CarrierVerification, cur.ExpectedProviderPlan, cur.ExpectedProviderBillingCode, cur.CatalogueMappingFingerprint)
		}
		if cur.CatalogueMappingVerifiedAt == nil || !cur.CatalogueMappingVerifiedAt.Equal(want.MappingVerifiedAt) ||
			cur.CarrierCodesVerifiedAt == nil || cur.CarrierCodesVerifiedAt.IsZero() {
			t.Fatalf("snapshot times = %v / %v", cur.CatalogueMappingVerifiedAt, cur.CarrierCodesVerifiedAt)
		}
		if h.gw.validates != 1 || h.carrier.calls != 1 {
			t.Fatalf("validations %d, catalogue calls %d", h.gw.validates, h.carrier.calls)
		}
		if h.gw.sends != 1 || h.gw.lastSent == nil || h.gw.lastSent.ExpectedProviderPlan != want.CarrierCode ||
			h.gw.lastSent.ExpectedProviderBillingCode != want.BillingCode {
			t.Fatalf("sent %d, last %+v", h.gw.sends, h.gw.lastSent)
		}
		h.gw.provider(b.tenant, b.brand, a.ProvisioningID, domain.ProviderConfirmed, "2065550191", "")
		h.tick(time.Minute)
		assertActive(t, h, a, "2065550191")
		// The worker never asks the catalogue: it works from the snapshot.
		if h.carrier.calls != 1 {
			t.Fatalf("the worker called the catalogue: %d calls", h.carrier.calls)
		}
	})
}

func TestUnverifiedCarrierCodesAreRefusedBeforeAnyWrite(t *testing.T) {
	key := func(b brand) string { return b.tenant + "|" + b.brand + "|" + b.product }
	cases := []struct {
		name  string
		setup func(h *harness, b brand)
		want  error
	}{
		{"not verified in the catalogue", func(h *harness, b brand) { delete(h.carrier.codes, key(b)) }, domain.ErrCarrierCodesNotVerified},
		{"catalogue unavailable", func(h *harness, b brand) { h.carrier.err = domain.ErrCarrierVerificationUnavailable }, domain.ErrCarrierVerificationUnavailable},
		{"no catalogue credential", func(h *harness, b brand) { h.carrier.configured[b.tenant+"|"+b.brand] = false }, domain.ErrCarrierVerificationUnavailable},
		{"answer for another brand", func(h *harness, b brand) { h.carrier.codes[key(b)].BrandID = "b2000000-0000-4000-8000-0000000000ff" }, domain.ErrCarrierCodesNotVerified},
		{"answer for another product", func(h *harness, b brand) { h.carrier.codes[key(b)].ProductID = "d1000000-0000-4000-8000-0000000000ff" }, domain.ErrCarrierCodesNotVerified},
		{"state not VERIFIED", func(h *harness, b brand) { h.carrier.codes[key(b)].CarrierMappingState = "EXEMPT_LEGACY" }, domain.ErrCarrierCodesNotVerified},
		{"internal SKU as plan", func(h *harness, b brand) { h.carrier.codes[key(b)].CarrierCode = "DXT0001" }, domain.ErrCarrierCodesNotVerified},
		{"internal SKU as billing", func(h *harness, b brand) { h.carrier.codes[key(b)].BillingCode = "dxt0002" }, domain.ErrCarrierCodesNotVerified},
		{"empty billing code", func(h *harness, b brand) { h.carrier.codes[key(b)].BillingCode = " " }, domain.ErrCarrierCodesNotVerified},
		{"malformed fingerprint", func(h *harness, b brand) { h.carrier.codes[key(b)].MappingFingerprint = "sha256:abc" }, domain.ErrCarrierCodesNotVerified},
		{"no verification time", func(h *harness, b brand) { h.carrier.codes[key(b)].MappingVerifiedAt = time.Time{} }, domain.ErrCarrierCodesNotVerified},
		{"provider plan differs", func(h *harness, b brand) {
			h.gw.resolved[rk(b.tenant, b.brand, b.plan, b.billing)] = [2]string{"SYN-OTHER", "SYN-BILL-" + b.billing}
		}, domain.ErrProviderMappingMismatch},
		{"provider billing differs", func(h *harness, b brand) {
			h.gw.resolved[rk(b.tenant, b.brand, b.plan, b.billing)] = [2]string{"SYN-PLAN-" + b.plan, "SYN-OTHER"}
		}, domain.ErrProviderMappingMismatch},
		{"unmapped at the gateway", func(h *harness, b brand) { delete(h.gw.resolved, rk(b.tenant, b.brand, b.plan, b.billing)) }, domain.ErrProviderMappingMismatch},
		{"billing not product-specific (Transatel)", func(h *harness, b brand) { h.gw.billingNotSpecific[b.tenant+"|"+b.brand] = true }, domain.ErrProviderBillingUnverifiable},
		{"gateway without the validate endpoint", func(h *harness, b brand) {
			h.gw.validateErr = &GatewayError{HTTPStatus: 404, Code: "NOT_FOUND", Message: "not found"}
		}, domain.ErrCarrierVerificationUnavailable},
		{"unknown validation result", func(h *harness, b brand) { h.gw.validateResult = "SOMETHING_NEW" }, domain.ErrCarrierVerificationUnavailable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			forBothBrands(t, func(t *testing.T, h *harness, b brand) {
				h.stock(b, 1, "ESIM")
				c.setup(h, b)
				_, _, err := h.uc.Submit(context.Background(), request(b, "web-23101"))
				if !errors.Is(err, c.want) {
					t.Fatalf("Submit = %v, want %v", err, c.want)
				}
				assertNothingCreated(t, h)
			})
		})
	}
}

func TestDispatchRefusesMappingDrift(t *testing.T) {
	forBothBrands(t, func(t *testing.T, h *harness, b brand) {
		h.stock(b, 1, "ESIM")
		h.gw.refuseDown = true
		a := mustSubmit(t, h, request(b, "web-23201"))
		if cur := current(t, h, a); cur.Status != domain.StatusSIMReserved || h.gw.sends != 0 {
			t.Fatalf("after an unsent attempt = %s, %d sends", cur.Status, h.gw.sends)
		}
		// The gateway's mapping changes after the order was accepted.
		h.gw.refuseDown = false
		h.gw.resolved[rk(b.tenant, b.brand, b.plan, b.billing)] = [2]string{"SYN-DRIFTED", "SYN-BILL-" + b.billing}
		calls := h.carrier.calls
		h.tick(time.Minute)
		cur := current(t, h, a)
		if cur.Status != domain.StatusFailed || cur.FailureCode != domain.FailureCarrierCodeMismatch || h.gw.sends != 0 {
			t.Fatalf("after drift = %s/%s, %d sends", cur.Status, cur.FailureCode, h.gw.sends)
		}
		if s := h.repo.sim(cur.SIMID); s.status != "INVENTORY" || s.verification != domain.SIMVerified {
			t.Fatalf("SIM after a pre-dispatch refusal = %s/%s", s.status, s.verification)
		}
		if h.orders.status[cur.OrderID] != order.StatusFailed || h.prov.status[cur.ProvisioningID] != provisioning.StatusFailed {
			t.Fatal("order and provisioning not failed")
		}
		// Terminal: later ticks send nothing and never consult the catalogue.
		h.gw.resolved[rk(b.tenant, b.brand, b.plan, b.billing)] = [2]string{"SYN-PLAN-" + b.plan, "SYN-BILL-" + b.billing}
		h.tick(time.Hour)
		if h.gw.sends != 0 || h.carrier.calls != calls || current(t, h, a).Status != domain.StatusFailed {
			t.Fatalf("a failed activation moved: %d sends, %d catalogue calls", h.gw.sends, h.carrier.calls-calls)
		}
	})
}

func TestDispatchRefusesBillingThatBecameUnverifiable(t *testing.T) {
	forBothBrands(t, func(t *testing.T, h *harness, b brand) {
		h.stock(b, 1, "ESIM")
		h.gw.refuseDown = true
		a := mustSubmit(t, h, request(b, "web-23202"))
		h.gw.refuseDown = false
		h.gw.billingNotSpecific[b.tenant+"|"+b.brand] = true
		h.tick(time.Minute)
		if cur := current(t, h, a); cur.Status != domain.StatusFailed || cur.FailureCode != domain.FailureCarrierCodeMismatch || h.gw.sends != 0 {
			t.Fatalf("after billing became unverifiable = %s/%s, %d sends", cur.Status, cur.FailureCode, h.gw.sends)
		}
	})
}

// seedUnsent submits with the gateway down so the activation stays unsent,
// then rewrites its carrier fields as a row of another vintage would hold.
func seedUnsent(t *testing.T, h *harness, b brand, ref string, edit func(a *domain.Activation)) *domain.Activation {
	t.Helper()
	h.gw.refuseDown = true
	a := mustSubmit(t, h, request(b, ref))
	h.gw.refuseDown = false
	edit(h.repo.activations[a.ActivationID])
	return a
}

func TestGrandfatheredActivationsContinueWithoutExpectedCodes(t *testing.T) {
	forBothBrands(t, func(t *testing.T, h *harness, b brand) {
		h.stock(b, 1, "ESIM")
		a := seedUnsent(t, h, b, "web-23301", func(x *domain.Activation) {
			x.CarrierVerification = domain.CarrierGrandfathered
			x.ExpectedProviderPlan, x.ExpectedProviderBillingCode, x.CatalogueMappingFingerprint = "", "", ""
			x.CatalogueMappingVerifiedAt, x.CarrierCodesVerifiedAt = nil, nil
		})
		// The catalogue no longer vouches for the product: irrelevant to an
		// activation accepted before issue #230.
		delete(h.carrier.codes, b.tenant+"|"+b.brand+"|"+b.product)
		calls := h.carrier.calls
		h.tick(time.Minute)
		if cur := current(t, h, a); cur.Status != domain.StatusSubmitted || h.gw.sends != 1 {
			t.Fatalf("grandfathered = %s, %d sends", cur.Status, h.gw.sends)
		}
		if h.gw.lastSent.ExpectedProviderPlan != "" || h.gw.lastSent.ExpectedProviderBillingCode != "" {
			t.Fatalf("a grandfathered activation was sent with expected codes: %+v", h.gw.lastSent)
		}
		if h.carrier.calls != calls {
			t.Fatal("the worker called the catalogue")
		}
		h.gw.provider(b.tenant, b.brand, a.ProvisioningID, domain.ProviderConfirmed, "2065550192", "")
		h.tick(time.Minute)
		assertActive(t, h, a, "2065550192")
	})
}

func TestDispatchRefusesAnActivationWithoutAUsableCarrierVerification(t *testing.T) {
	cases := map[string]func(a *domain.Activation){
		"no verification":               func(a *domain.Activation) { a.CarrierVerification = "" },
		"unknown verification":          func(a *domain.Activation) { a.CarrierVerification = "TRUSTED" },
		"verified without a plan":       func(a *domain.Activation) { a.ExpectedProviderPlan = "" },
		"verified without billing":      func(a *domain.Activation) { a.ExpectedProviderBillingCode = "" },
		"verified with an internal SKU": func(a *domain.Activation) { a.ExpectedProviderPlan = "DXT0001" },
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			forBothBrands(t, func(t *testing.T, h *harness, b brand) {
				h.stock(b, 1, "ESIM")
				a := seedUnsent(t, h, b, "web-23401", edit)
				calls := h.gw.activates
				h.tick(time.Minute)
				cur := current(t, h, a)
				if cur.Status != domain.StatusFailed || cur.FailureCode != domain.FailureCarrierCodeMismatch || h.gw.sends != 0 {
					t.Fatalf("= %s/%s, %d sends", cur.Status, cur.FailureCode, h.gw.sends)
				}
				// Refused by Order Management itself: the gateway is not asked.
				if h.gw.activates != calls {
					t.Fatalf("the gateway was called %d times for an unusable snapshot", h.gw.activates-calls)
				}
				if s := h.repo.sim(cur.SIMID); s.status != "INVENTORY" || s.verification != domain.SIMVerified {
					t.Fatalf("SIM = %s/%s", s.status, s.verification)
				}
			})
		})
	}
}

func TestReplayedSubmissionIsNotReverified(t *testing.T) {
	forBothBrands(t, func(t *testing.T, h *harness, b brand) {
		h.stock(b, 1, "ESIM")
		a := mustSubmit(t, h, request(b, "web-23501"))
		// Even if the catalogue now refuses, the replay returns the same
		// activation without asking again or creating anything.
		delete(h.carrier.codes, b.tenant+"|"+b.brand+"|"+b.product)
		calls, validates := h.carrier.calls, h.gw.validates
		again, created, err := h.uc.Submit(context.Background(), request(b, "web-23501"))
		if err != nil || created || again.ActivationID != a.ActivationID {
			t.Fatalf("replay = %v, created %v", err, created)
		}
		if h.carrier.calls != calls || h.gw.validates != validates || h.repo.creates != 1 {
			t.Fatalf("replay re-verified: catalogue %d, validates %d, creates %d", h.carrier.calls-calls, h.gw.validates-validates, h.repo.creates)
		}
	})
}
