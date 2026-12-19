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

// The retail order-to-activation saga, for both brands. Every scenario runs
// once per brand, each in its own tenant with its own stock and gateway
// credential.

func forBothBrands(t *testing.T, fn func(t *testing.T, h *harness, b brand)) {
	for _, b := range brands {
		t.Run(b.name, func(t *testing.T) {
			h := newHarness()
			fn(t, h, b)
		})
	}
}

func mustSubmit(t *testing.T, h *harness, req SubmitRequest) *domain.Activation {
	t.Helper()
	a, created, err := h.uc.Submit(context.Background(), req)
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if !created {
		t.Fatal("Submit did not create the activation")
	}
	return a
}

func current(t *testing.T, h *harness, a *domain.Activation) *domain.Activation {
	t.Helper()
	cur, err := h.repo.Get(context.Background(), a.TenantID, a.ActivationID)
	if err != nil || cur == nil {
		t.Fatalf("activation gone: %v", err)
	}
	return cur
}

func assertActive(t *testing.T, h *harness, a *domain.Activation, msisdn string) {
	t.Helper()
	cur := current(t, h, a)
	if cur.Status != domain.StatusActive || cur.MSISDN != msisdn || cur.ConfirmedBy == "" || cur.ConfirmedAt == nil {
		t.Fatalf("activation = %s (msisdn %q, by %q), want ACTIVE with %s", cur.Status, cur.MSISDN, cur.ConfirmedBy, msisdn)
	}
	if s := h.repo.sim(cur.SIMID); s.status != "ACTIVATED" || s.msisdn != msisdn {
		t.Fatalf("SIM = %s %q, want ACTIVATED with the number", s.status, s.msisdn)
	}
	if got := h.prov.status[cur.ProvisioningID]; got != provisioning.StatusActivated || h.prov.network[cur.ProvisioningID] != msisdn ||
		h.prov.ref[cur.ProvisioningID] == "" {
		t.Fatalf("provisioning = %s (ref %q), want ACTIVATED with a provider reference", got, h.prov.ref[cur.ProvisioningID])
	}
	if got := h.orders.status[cur.OrderID]; got != order.StatusActive {
		t.Fatalf("order = %s, want ACTIVE", got)
	}
	if h.out.count(domain.EventActivated) != 1 || h.out.count("sim.record.activated.v1") != 1 {
		t.Fatalf("events = %v", h.out.events)
	}
}

// ─── success ─────────────────────────────────────────────────────────────────

func TestSuccessfulActivationIsActiveOnlyOnProviderEvidence(t *testing.T) {
	forBothBrands(t, func(t *testing.T, h *harness, b brand) {
		h.stock(b, 2, "ESIM")
		a := mustSubmit(t, h, request(b, "web-1001"))

		// Sent once, accepted, not active: HTTP acceptance is not confirmation.
		if a.Status != domain.StatusSubmitted || h.gw.sends != 1 {
			t.Fatalf("after submit: %s, %d sends", a.Status, h.gw.sends)
		}
		if h.prov.status[a.ProvisioningID] != provisioning.StatusInProgress || h.orders.status[a.OrderID] != order.StatusProvisioning {
			t.Fatalf("provisioning %s, order %s", h.prov.status[a.ProvisioningID], h.orders.status[a.OrderID])
		}
		if s := h.repo.sim(a.SIMID); s.status != "ASSIGNED" {
			t.Fatalf("SIM %s, want reserved", s.status)
		}

		// The provider confirms; the worker applies it.
		h.gw.provider(b.tenant, b.brand, a.ProvisioningID, domain.ProviderConfirmed, "2065550100", "")
		h.tick(time.Minute)
		assertActive(t, h, a, "2065550100")
		if h.gw.sends != 1 {
			t.Fatalf("%d sends, want 1", h.gw.sends)
		}
		// Every gateway call was made as this brand.
		for _, c := range h.gw.calls {
			if c != b.tenant+"|"+b.brand {
				t.Fatalf("gateway called as %s", c)
			}
		}
	})
}

func TestConfirmedWithoutANumberWaits(t *testing.T) {
	forBothBrands(t, func(t *testing.T, h *harness, b brand) {
		h.stock(b, 1, "ESIM")
		a := mustSubmit(t, h, request(b, "web-1002"))
		h.gw.provider(b.tenant, b.brand, a.ProvisioningID, domain.ProviderConfirmed, "", "")
		h.tick(time.Minute)
		if cur := current(t, h, a); cur.Status != domain.StatusSubmitted {
			t.Fatalf("confirmed without a number = %s, want still SUBMITTED", cur.Status)
		}
		h.gw.provider(b.tenant, b.brand, a.ProvisioningID, domain.ProviderConfirmed, "2065550101", "")
		h.tick(10 * time.Minute)
		assertActive(t, h, a, "2065550101")
	})
}

// ─── duplicates ──────────────────────────────────────────────────────────────

func TestDuplicateOrderIsTheSameActivation(t *testing.T) {
	forBothBrands(t, func(t *testing.T, h *harness, b brand) {
		h.stock(b, 3, "ESIM")
		a := mustSubmit(t, h, request(b, "web-2001"))

		again, created, err := h.uc.Submit(context.Background(), request(b, "web-2001"))
		if err != nil || created || again.ActivationID != a.ActivationID {
			t.Fatalf("resubmission = %v created=%v err=%v", again, created, err)
		}
		changed := request(b, "web-2001")
		changed.PostalCode = "10001"
		if _, _, err := h.uc.Submit(context.Background(), changed); !errors.Is(err, domain.ErrExternalReferenceConflict) {
			t.Fatalf("reference reused for a different order: %v", err)
		}
		if h.repo.creates != 1 || h.gw.sends != 1 {
			t.Fatalf("%d activations, %d sends; want 1 and 1", h.repo.creates, h.gw.sends)
		}
		reserved := 0
		for _, s := range h.repo.sims {
			if s.status != "INVENTORY" {
				reserved++
			}
		}
		if reserved != 1 {
			t.Fatalf("%d SIMs reserved, want 1", reserved)
		}
	})
}

func TestDuplicateConfirmationAppliesOnce(t *testing.T) {
	forBothBrands(t, func(t *testing.T, h *harness, b brand) {
		h.stock(b, 1, "ESIM")
		a := mustSubmit(t, h, request(b, "web-2101"))
		h.gw.provider(b.tenant, b.brand, a.ProvisioningID, domain.ProviderConfirmed, "2065550102", "")
		// The same evidence processed repeatedly, and the step re-run directly.
		for i := 0; i < 3; i++ {
			h.tick(time.Minute)
			if err := h.uc.Advance(context.Background(), a.TenantID, a.ActivationID); err != nil {
				t.Fatal(err)
			}
		}
		assertActive(t, h, a, "2065550102")
		if h.prov.completed != 1 {
			t.Fatalf("provisioning completed %d times", h.prov.completed)
		}
	})
}

// ─── refused before anything is created ──────────────────────────────────────

func TestPaymentFailureCreatesNothing(t *testing.T) {
	forBothBrands(t, func(t *testing.T, h *harness, b brand) {
		h.stock(b, 1, "ESIM")
		missing := request(b, "web-3001")
		missing.Payment.AuthorizationReference = ""
		if _, _, err := h.uc.Submit(context.Background(), missing); !errors.Is(err, domain.ErrPaymentMissing) {
			t.Fatalf("no authorisation: %v", err)
		}
		short := request(b, "web-3002")
		short.Payment.AmountMinor = 4499
		if _, _, err := h.uc.Submit(context.Background(), short); !errors.Is(err, domain.ErrPaymentMismatch) {
			t.Fatalf("short authorisation: %v", err)
		}
		over := request(b, "web-3003")
		over.Items = append(over.Items, Item{ProductID: b.product, Quantity: 2, AmountMinor: 1000})
		if _, _, err := h.uc.Submit(context.Background(), over); !errors.Is(err, domain.ErrPaymentMismatch) {
			t.Fatalf("authorisation below a multi-line total: %v", err)
		}
		if len(h.orders.status) != 0 || h.repo.creates != 0 || h.gw.sends != 0 {
			t.Fatal("a refused payment created something")
		}
	})
}

func TestNoSIMAvailable(t *testing.T) {
	forBothBrands(t, func(t *testing.T, h *harness, b brand) {
		// Stock of the other type, unverified stock, and the other brand's
		// stock are all unavailable.
		h.stock(b, 1, "PHYSICAL")
		h.repo.addSIM(b.tenant, b.brand, "8901260000000009999", "ESIM", domain.SIMUnverified)
		for _, other := range brands {
			if other.name != b.name {
				h.stock(other, 2, "ESIM")
			}
		}
		if _, _, err := h.uc.Submit(context.Background(), request(b, "web-4001")); !errors.Is(err, domain.ErrNoSIMAvailable) {
			t.Fatalf("no eligible SIM: %v", err)
		}
		named := request(b, "web-4002")
		named.ICCID = "8901260000000009999" // the unverified one
		if _, _, err := h.uc.Submit(context.Background(), named); !errors.Is(err, domain.ErrSIMNotAvailable) {
			t.Fatalf("unverified named SIM: %v", err)
		}
		if h.repo.creates != 0 || h.gw.sends != 0 {
			t.Fatal("an activation was recorded or sent without a SIM")
		}
	})
}

func TestInvalidPlanMapping(t *testing.T) {
	forBothBrands(t, func(t *testing.T, h *harness, b brand) {
		h.stock(b, 1, "ESIM")
		// No plan reference on the brand's route: refused before anything.
		pol := h.routes.policies[b.tenant+"|"+b.brand+"|"+b.product]
		plan := pol.PlanReference
		pol.PlanReference = ""
		if _, _, err := h.uc.Submit(context.Background(), request(b, "web-5001")); !errors.Is(err, domain.ErrPlanMapping) {
			t.Fatalf("route without plan reference: %v", err)
		}
		// A MANUAL route is not an API activation.
		pol.PlanReference, pol.FulfilmentRoute = plan, provisioning.RouteManual
		if _, _, err := h.uc.Submit(context.Background(), request(b, "web-5002")); !errors.Is(err, domain.ErrPlanMapping) {
			t.Fatalf("manual route: %v", err)
		}
		pol.FulfilmentRoute = provisioning.RouteAPI
		if h.repo.creates != 0 {
			t.Fatal("refused submissions created activations")
		}

		// The reference is not registered in the gateway's mappings: refused
		// before dispatch, so the activation fails and the SIM stays eligible.
		h.gw.refuseInvalid = true
		a := mustSubmit(t, h, request(b, "web-5003"))
		cur := current(t, h, a)
		if cur.Status != domain.StatusFailed || cur.FailureCode != domain.FailurePlanMappingInvalid || h.gw.sends != 0 {
			t.Fatalf("unregistered mapping = %s/%s, %d sends", cur.Status, cur.FailureCode, h.gw.sends)
		}
		if s := h.repo.sim(cur.SIMID); s.status != "INVENTORY" || s.verification != domain.SIMVerified {
			t.Fatalf("SIM after a pre-dispatch refusal = %s/%s, want back in verified stock", s.status, s.verification)
		}
		if h.orders.status[cur.OrderID] != order.StatusFailed || h.prov.status[cur.ProvisioningID] != provisioning.StatusFailed {
			t.Fatal("order and provisioning not failed")
		}
	})
}

// ─── provider outcomes ───────────────────────────────────────────────────────

func TestProviderRejection(t *testing.T) {
	forBothBrands(t, func(t *testing.T, h *harness, b brand) {
		h.stock(b, 1, "ESIM")
		a := mustSubmit(t, h, request(b, "web-6001"))
		h.gw.provider(b.tenant, b.brand, a.ProvisioningID, domain.ProviderRejected, "", "107")
		h.tick(time.Minute)
		cur := current(t, h, a)
		if cur.Status != domain.StatusFailed || cur.FailureCode != domain.FailureProviderRejected || cur.ProviderResultCode != "107" {
			t.Fatalf("rejected = %s/%s/%s", cur.Status, cur.FailureCode, cur.ProviderResultCode)
		}
		// The refusal may concern the SIM: back in stock, but not reservable
		// until re-verified.
		if s := h.repo.sim(cur.SIMID); s.status != "INVENTORY" || s.verification != domain.SIMUnverified {
			t.Fatalf("SIM after rejection = %s/%s", s.status, s.verification)
		}
		if h.orders.status[cur.OrderID] != order.StatusFailed || h.prov.status[cur.ProvisioningID] != provisioning.StatusFailed {
			t.Fatal("order and provisioning not failed")
		}
		if h.gw.sends != 1 || h.out.count(domain.EventFailed) != 1 || h.out.count("sim.record.released.v1") != 1 {
			t.Fatalf("sends %d, events %v", h.gw.sends, h.out.events)
		}
	})
}

func TestTimeoutIsReconciledNeverResent(t *testing.T) {
	forBothBrands(t, func(t *testing.T, h *harness, b brand) {
		h.stock(b, 1, "ESIM")
		// The request reaches the provider and the answer is lost.
		h.gw.loseAnswer = true
		a := mustSubmit(t, h, request(b, "web-7001"))
		cur := current(t, h, a)
		if cur.Status != domain.StatusSubmitted || cur.ProviderStatus != domain.ProviderOutcomeUnknown {
			t.Fatalf("after a lost answer = %s/%s, want SUBMITTED/OUTCOME_UNKNOWN", cur.Status, cur.ProviderStatus)
		}
		for i := 0; i < 5; i++ {
			h.tick(5 * time.Minute)
		}
		if h.gw.sends != 1 || h.gw.activates != 1 {
			t.Fatalf("an ambiguous activation was sent %d times (%d calls)", h.gw.sends, h.gw.activates)
		}
		if s := h.repo.sim(cur.SIMID); s.status != "ASSIGNED" {
			t.Fatalf("SIM released while the outcome is unknown: %s", s.status)
		}
		// Provider state, read by ICCID, settles it.
		h.gw.provider(b.tenant, b.brand, a.ProvisioningID, domain.ProviderConfirmed, "2065550103", "")
		h.tick(5 * time.Minute)
		assertActive(t, h, a, "2065550103")
	})
}

func TestRefusedBeforeDispatchIsSentLater(t *testing.T) {
	forBothBrands(t, func(t *testing.T, h *harness, b brand) {
		h.stock(b, 1, "ESIM")
		h.gw.refuseDown = true
		a := mustSubmit(t, h, request(b, "web-7101"))
		if cur := current(t, h, a); cur.Status != domain.StatusSIMReserved || h.gw.sends != 0 {
			t.Fatalf("after an unsent attempt = %s, %d sends", cur.Status, h.gw.sends)
		}
		h.gw.refuseDown = false
		h.tick(time.Minute)
		if cur := current(t, h, a); cur.Status != domain.StatusSubmitted || h.gw.sends != 1 {
			t.Fatalf("after the gateway recovered = %s, %d sends", cur.Status, h.gw.sends)
		}
	})
}

func TestPendingBecomesRequiresAttentionOnceAndKeepsTheSIM(t *testing.T) {
	forBothBrands(t, func(t *testing.T, h *harness, b brand) {
		h.stock(b, 1, "ESIM")
		a := mustSubmit(t, h, request(b, "web-8001"))
		for i := 0; i < 30; i++ {
			h.tick(5 * time.Minute)
		}
		cur := current(t, h, a)
		if cur.Status != domain.StatusRequiresAttention || h.out.count(domain.EventAttentionRequired) != 1 {
			t.Fatalf("long-pending = %s, %d attention events", cur.Status, h.out.count(domain.EventAttentionRequired))
		}
		if s := h.repo.sim(cur.SIMID); s.status != "ASSIGNED" || h.gw.sends != 1 {
			t.Fatalf("SIM %s, %d sends", s.status, h.gw.sends)
		}
		// Evidence arriving late still completes it.
		h.gw.provider(b.tenant, b.brand, a.ProvisioningID, domain.ProviderConfirmed, "2065550104", "")
		h.tick(31 * time.Minute)
		assertActive(t, h, a, "2065550104")
	})
}

// ─── concurrency, isolation, recovery ────────────────────────────────────────

func TestConcurrentOrdersTakeDifferentSIMs(t *testing.T) {
	forBothBrands(t, func(t *testing.T, h *harness, b brand) {
		h.stock(b, 2, "ESIM")
		type res struct {
			a   *domain.Activation
			err error
		}
		results := make(chan res, 3)
		for i := 0; i < 3; i++ {
			go func(i int) {
				a, _, err := h.uc.Submit(context.Background(), request(b, "web-9"+string(rune('0'+i))))
				results <- res{a, err}
			}(i)
		}
		sims := map[string]bool{}
		noSIM := 0
		for i := 0; i < 3; i++ {
			r := <-results
			switch {
			case errors.Is(r.err, domain.ErrNoSIMAvailable):
				noSIM++
			case r.err != nil:
				t.Fatalf("submit: %v", r.err)
			default:
				if sims[r.a.SIMID] {
					t.Fatalf("two orders took SIM %s", r.a.SIMID)
				}
				sims[r.a.SIMID] = true
			}
		}
		if len(sims) != 2 || noSIM != 1 {
			t.Fatalf("%d SIMs taken, %d refused; want 2 and 1", len(sims), noSIM)
		}
	})
}

func TestCrossTenantAndCrossBrandAccessIsNotFound(t *testing.T) {
	h := newHarness()
	zm, dx := brands[0], brands[1]
	h.stock(zm, 1, "ESIM")
	a := mustSubmit(t, h, request(zm, "web-10001"))

	ctx := context.Background()
	if _, err := h.uc.Get(ctx, dx.tenant, dx.brand, a.ActivationID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("DriverX read Zoiko Mobile USA's activation: %v", err)
	}
	if _, err := h.uc.Get(ctx, zm.tenant, dx.brand, a.ActivationID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("another brand in the tenant read it: %v", err)
	}
	if _, err := h.uc.GetByExternalReference(ctx, dx.tenant, dx.brand, "web-10001"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("DriverX found it by reference: %v", err)
	}
	if got, err := h.uc.Get(ctx, zm.tenant, zm.brand, a.ActivationID); err != nil || got.ActivationID != a.ActivationID {
		t.Fatalf("own read: %v", err)
	}
	// DriverX has no stock of its own: Zoiko Mobile USA's is never used.
	h.stock(zm, 3, "ESIM")
	if _, _, err := h.uc.Submit(ctx, request(dx, "web-10002")); !errors.Is(err, domain.ErrNoSIMAvailable) {
		t.Fatalf("DriverX order with only Zoiko Mobile USA stock: %v", err)
	}
	// A brand without a gateway credential creates nothing.
	delete(h.gw.configured, dx.tenant+"|"+dx.brand)
	h.stock(dx, 1, "ESIM")
	if _, _, err := h.uc.Submit(ctx, request(dx, "web-10003")); !errors.Is(err, domain.ErrUnavailable) {
		t.Fatalf("brand without credential: %v", err)
	}
	// A tenant-level credential (no brand) cannot submit.
	tenantWide := request(zm, "web-10004")
	tenantWide.BrandID = zeroBrand
	if _, _, err := h.uc.Submit(ctx, tenantWide); !errors.Is(err, domain.ErrBrandRequired) {
		t.Fatalf("tenant-wide credential: %v", err)
	}
}

func TestRecoveryAfterInterruption(t *testing.T) {
	forBothBrands(t, func(t *testing.T, h *harness, b brand) {
		h.stock(b, 2, "ESIM")

		// 1. Interrupted after the order and reservation committed, before
		//    the first send: the worker sends it.
		h.gw.statusErr = errors.New("gateway unreachable")
		a := mustSubmit(t, h, request(b, "web-11001"))
		if cur := current(t, h, a); cur.Status != domain.StatusSIMReserved || h.gw.sends != 0 {
			t.Fatalf("interrupted before send = %s, %d sends", cur.Status, h.gw.sends)
		}
		h.gw.statusErr = nil
		h.tick(time.Minute)
		if cur := current(t, h, a); cur.Status != domain.StatusSubmitted || h.gw.sends != 1 {
			t.Fatalf("resumed = %s, %d sends", cur.Status, h.gw.sends)
		}

		// 2. Interrupted after the provider confirmed, before Order Management
		//    applied it: the next tick applies it, once.
		h.gw.provider(b.tenant, b.brand, a.ProvisioningID, domain.ProviderConfirmed, "2065550105", "")
		h.gw.statusErr = errors.New("gateway unreachable")
		h.tick(time.Minute)
		if cur := current(t, h, a); cur.Status != domain.StatusSubmitted {
			t.Fatalf("applied without evidence: %s", cur.Status)
		}
		h.gw.statusErr = nil
		h.tick(10 * time.Minute)
		assertActive(t, h, a, "2065550105")

		// 3. The record says SIM_RESERVED but the send did reach the provider
		//    (crash between send and write): found by status, not resent.
		b2 := mustSubmit(t, h, request(b, "web-11002"))
		sends, calls := h.gw.sends, h.gw.activates
		h.repo.mu.Lock()
		rec := h.repo.activations[b2.ActivationID]
		rec.Status, rec.NextCheckAt = domain.StatusSIMReserved, h.now
		h.repo.mu.Unlock()
		h.tick(time.Minute)
		if cur := current(t, h, b2); cur.Status != domain.StatusSubmitted || h.gw.sends != sends || h.gw.activates != calls {
			t.Fatalf("resumed after a lost write = %s, %d extra sends, %d extra calls", cur.Status, h.gw.sends-sends, h.gw.activates-calls)
		}
	})
}

func TestRequestValidation(t *testing.T) {
	h := newHarness()
	b := brands[0]
	cases := map[string]func(r *SubmitRequest){
		"reference":   func(r *SubmitRequest) { r.ExternalOrderReference = "" },
		"customer":    func(r *SubmitRequest) { r.CustomerID = "x" },
		"sim type":    func(r *SubmitRequest) { r.SIMType = "NANO" },
		"postal code": func(r *SubmitRequest) { r.PostalCode = "981" },
		"iccid":       func(r *SubmitRequest) { r.ICCID = "123" },
		"no items":    func(r *SubmitRequest) { r.Items = nil },
		"product":     func(r *SubmitRequest) { r.Items[0].ProductID = "e1000000-0000-4000-8000-000000000009" },
		"e911": func(r *SubmitRequest) {
			r.EmergencyAddress = &domain.EmergencyAddress{Street1: "1 Main", City: "Seattle", State: "Washington", PostalCode: "98101"}
		},
	}
	for name, mutate := range cases {
		r := request(b, "web-v")
		mutate(&r)
		var verr *ValidationError
		if _, _, err := h.uc.Submit(context.Background(), r); !errors.As(err, &verr) {
			t.Errorf("%s: %v, want a validation error", name, err)
		}
	}
}

// ─── review fixes (2026-12-18) ───────────────────────────────────────────────

// Once the gateway has acknowledged an activation, a later "nothing was sent"
// (its record gone, or the brand's connection replaced) is never a reason to
// send again: the activation needs people, and keeps its SIM.
func TestAcknowledgedActivationIsNeverResentWhenTheGatewayLosesItsRecord(t *testing.T) {
	forBothBrands(t, func(t *testing.T, h *harness, b brand) {
		h.stock(b, 2, "ESIM")
		a := mustSubmit(t, h, request(b, "web-9001"))
		if cur := current(t, h, a); cur.Status != domain.StatusSubmitted || h.gw.activates != 1 {
			t.Fatalf("after submit = %s, %d activations", cur.Status, h.gw.activates)
		}
		h.gw.mu.Lock()
		delete(h.gw.claims, gk(b.tenant, b.brand, a.ProvisioningID))
		h.gw.mu.Unlock()

		for i := 0; i < 4; i++ {
			h.tick(time.Hour)
		}
		cur := current(t, h, a)
		if cur.Status != domain.StatusRequiresAttention {
			t.Fatalf("status = %s, want REQUIRES_ATTENTION", cur.Status)
		}
		if h.gw.activates != 1 || h.gw.sends != 1 {
			t.Fatalf("re-sent: %d activations, %d sends", h.gw.activates, h.gw.sends)
		}
		if s := h.repo.sim(cur.SIMID); s.status != "ASSIGNED" {
			t.Fatalf("SIM %s, want still reserved", s.status)
		}
		if n := h.out.count(domain.EventAttentionRequired); n != 1 {
			t.Fatalf("%d attention events, want 1", n)
		}
	})
}

// The PSP authorisation pays for one activation, whichever tenant sends it.
func TestAPaymentAuthorisationPaysForOneActivationAcrossTenants(t *testing.T) {
	h := newHarness()
	zm, dx := brands[0], brands[1]
	h.stock(zm, 2, "ESIM")
	h.stock(dx, 1, "ESIM")
	first := request(zm, "web-9101")
	mustSubmit(t, h, first)

	sameBrand := request(zm, "web-9102")
	sameBrand.Payment.AuthorizationReference = first.Payment.AuthorizationReference
	if _, _, err := h.uc.Submit(context.Background(), sameBrand); !errors.Is(err, domain.ErrPaymentReferenceReused) {
		t.Fatalf("reused by the same brand: %v", err)
	}
	otherTenant := request(dx, "web-9103")
	otherTenant.Payment.AuthorizationReference = first.Payment.AuthorizationReference
	otherTenant.Payment.Provider = "STRIPE" // the provider name is not case-sensitive
	if _, _, err := h.uc.Submit(context.Background(), otherTenant); !errors.Is(err, domain.ErrPaymentReferenceReused) {
		t.Fatalf("reused by another tenant: %v", err)
	}
	// The same order resubmitted is not a reuse.
	if _, created, err := h.uc.Submit(context.Background(), first); err != nil || created {
		t.Fatalf("resubmission: created=%v, %v", created, err)
	}
	if h.gw.sends != 1 {
		t.Fatalf("%d sends, want 1", h.gw.sends)
	}
}

func TestPaymentFieldsAreValidated(t *testing.T) {
	b := brands[0]
	for name, mutate := range map[string]func(*SubmitRequest){
		"lower-case currency stays valid": nil,
		"currency with a digit":           func(r *SubmitRequest) { r.Payment.Currency = "US1" },
		"reference with a space":          func(r *SubmitRequest) { r.Payment.AuthorizationReference = "pi 123" },
		"reference too long":              func(r *SubmitRequest) { r.Payment.AuthorizationReference = string(make([]byte, 256)) },
		"provider with a space":           func(r *SubmitRequest) { r.Payment.Provider = "my psp" },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness()
			h.stock(b, 1, "ESIM")
			req := request(b, "web-9201")
			if mutate == nil {
				req.Payment.Currency = "usd"
				if _, _, err := h.uc.Submit(context.Background(), req); err != nil {
					t.Fatalf("valid payment refused: %v", err)
				}
				return
			}
			mutate(&req)
			var verr *ValidationError
			if _, _, err := h.uc.Submit(context.Background(), req); !errors.As(err, &verr) {
				t.Fatalf("err = %v, want a validation error", err)
			}
			if h.repo.creates != 0 || h.gw.sends != 0 {
				t.Fatal("an invalid payment created something")
			}
		})
	}
}
