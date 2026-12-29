package manualtask_test

// Order activation for brands enrolled in product routing (issue #70): the
// order becomes ACTIVE only when every product on it is fulfilled on its
// registered route, through either the generic order ACTIVATE or manual task
// completion. Synthetic data only.

import (
	"context"
	"errors"
	"testing"

	"zoikonex/order-management-provisioning/internal/domain/fulfilmentroute"
	domain "zoikonex/order-management-provisioning/internal/domain/manualtask"
	"zoikonex/order-management-provisioning/internal/domain/order"
	"zoikonex/order-management-provisioning/internal/domain/provisioning"
	"zoikonex/order-management-provisioning/internal/usecase/fulfilmentgate"
	"zoikonex/order-management-provisioning/internal/usecase/manualtask"
	ucorder "zoikonex/order-management-provisioning/internal/usecase/order"
	ucprov "zoikonex/order-management-provisioning/internal/usecase/provisioning"
)

const (
	orderMulti      = "44444444-4444-4444-8444-4444444444d1" // API + MANUAL products
	orderAPIOnly    = "44444444-4444-4444-8444-4444444444d2"
	orderManualOnly = "44444444-4444-4444-8444-4444444444d3"
	orderNoItems    = "44444444-4444-4444-8444-4444444444d4"
)

func newGateRig(t *testing.T) (*routingRig, *fakeGateway) {
	t.Helper()
	g := &fakeGateway{}
	r := newRoutingRig(t, withGateway(g))
	r.addOrder(orderMulti, tenantA, brandX, productAPI, productManual)
	r.addOrder(orderAPIOnly, tenantA, brandX, productAPI)
	r.addOrder(orderManualOnly, tenantA, brandX, productManual)
	r.addOrder(orderNoItems, tenantA, brandX)
	return r, g
}

func (r *routingRig) orderStatus(id string) string {
	r.db.mu.Lock()
	defer r.db.mu.Unlock()
	return r.db.orders[id].Status
}

func (r *routingRig) mustCreate(t *testing.T, orderID, product string) string {
	t.Helper()
	p, err := r.create(tenantA, brandX, orderID, product, "", "")
	if err != nil {
		t.Fatalf("create %s/%s: %v", orderID, product, err)
	}
	return p.ProvisioningID
}

func (r *routingRig) start(t *testing.T, provID string) {
	t.Helper()
	if err := r.provs.StartProvisioning(actorCtx("sales-agent"), tenantA, provID); err != nil {
		t.Fatalf("start %s: %v", provID, err)
	}
}

// completeManual claims and completes the open task of provID through the queue.
func (r *routingRig) completeManual(t *testing.T, orderID, provID string) {
	t.Helper()
	tasks, _ := memTasks{r.db}.ListByOrder(context.Background(), tenantA, orderID)
	for _, task := range tasks {
		if task.ProvisioningID != provID || !domain.IsOpenStatus(task.Status) {
			continue
		}
		if _, err := r.queue.Claim(context.Background(), scopeX, task.TaskID, operator); err != nil {
			t.Fatalf("claim: %v", err)
		}
		if _, err := r.queue.Complete(context.Background(), scopeX, task.TaskID, operator,
			manualtask.CompleteInput{ProviderReference: "SYNTH-MANUAL-REF", NetworkIdentity: "000000000003"}); err != nil {
			t.Fatalf("complete: %v", err)
		}
		return
	}
	t.Fatalf("no open task for %s", provID)
}

func (r *routingRig) activate(orderID string) error {
	return r.orders.ActivateOrder(actorCtx("sales-agent"), tenantA, orderID)
}

func wantBlocked(t *testing.T, r *routingRig, orderID, step string) {
	t.Helper()
	if err := r.activate(orderID); !errors.Is(err, fulfilmentgate.ErrFulfilmentIncomplete) {
		t.Fatalf("%s: ActivateOrder err = %v, want ErrFulfilmentIncomplete", step, err)
	}
	if s := r.orderStatus(orderID); s != order.StatusProvisioning {
		t.Fatalf("%s: order is %s, want PROVISIONING", step, s)
	}
}

var completedAPI = &ucprov.APIFulfilmentResult{Outcome: ucprov.APIOutcomeCompleted, SupplierReference: "SYNTH-API-REF"}

// ─── Multiple products, step by step ─────────────────────────────────────────

func TestOrderActivatesOnlyWhenEveryProductIsFulfilled(t *testing.T) {
	r, g := newGateRig(t)

	wantBlocked(t, r, orderMulti, "no provisioning records")

	apiID := r.mustCreate(t, orderMulti, productAPI)
	wantBlocked(t, r, orderMulti, "manual product has no record")

	manualID := r.mustCreate(t, orderMulti, productManual)
	wantBlocked(t, r, orderMulti, "both records PENDING")

	// An open manual task blocks activation (the #68 rule, checked first).
	r.start(t, manualID)
	if err := r.activate(orderMulti); !errors.Is(err, domain.ErrManualFulfilmentRequired) {
		t.Fatalf("open manual task: err = %v", err)
	}

	// Completing the manual task fulfils its product but not the order: the
	// API product is still PENDING, so the order stays PROVISIONING.
	r.completeManual(t, orderMulti, manualID)
	if p := r.prov(manualID); p.Status != provisioning.StatusActivated {
		t.Fatalf("manual record = %s", p.Status)
	}
	if s := r.orderStatus(orderMulti); s != order.StatusProvisioning {
		t.Fatalf("manual completion activated the order with the API product outstanding (%s)", s)
	}
	wantBlocked(t, r, orderMulti, "API record PENDING")

	// The API product is fulfilled by a real adapter response.
	g.res = completedAPI
	r.start(t, apiID)
	if p := r.prov(apiID); p.Status != provisioning.StatusActivated {
		t.Fatalf("API record = %s", p.Status)
	}
	if err := r.activate(orderMulti); err != nil {
		t.Fatalf("all products fulfilled: %v", err)
	}
	if s := r.orderStatus(orderMulti); s != order.StatusActive {
		t.Fatalf("order = %s, want ACTIVE", s)
	}
}

// When the manual task is the last product to be fulfilled, completing it
// activates the order, as the #68 queue always did.
func TestManualCompletionActivatesTheOrderWhenItIsTheLastProduct(t *testing.T) {
	r, g := newGateRig(t)
	g.res = completedAPI
	apiID := r.mustCreate(t, orderMulti, productAPI)
	manualID := r.mustCreate(t, orderMulti, productManual)
	r.start(t, apiID)
	r.start(t, manualID)
	r.completeManual(t, orderMulti, manualID)
	if s := r.orderStatus(orderMulti); s != order.StatusActive {
		t.Fatalf("order = %s, want ACTIVE", s)
	}

	// A single-product manual order activates on completion.
	r2, _ := newGateRig(t)
	id := r2.mustCreate(t, orderManualOnly, productManual)
	r2.start(t, id)
	r2.completeManual(t, orderManualOnly, id)
	if s := r2.orderStatus(orderManualOnly); s != order.StatusActive {
		t.Fatalf("single manual product: order = %s, want ACTIVE", s)
	}
}

// ─── API records ─────────────────────────────────────────────────────────────

func TestPendingOrInProgressAPIRecordBlocksActivation(t *testing.T) {
	r, g := newGateRig(t)
	id := r.mustCreate(t, orderAPIOnly, productAPI)
	wantBlocked(t, r, orderAPIOnly, "PENDING (no gateway response)")

	g.res = &ucprov.APIFulfilmentResult{Outcome: ucprov.APIOutcomeAccepted, SupplierReference: "SYNTH-ACCEPTED"}
	r.start(t, id)
	if p := r.prov(id); p.Status != provisioning.StatusInProgress {
		t.Fatalf("record = %s", p.Status)
	}
	wantBlocked(t, r, orderAPIOnly, "IN_PROGRESS (accepted, not completed)")
}

func TestCallerProviderReferenceCannotBypassTheGate(t *testing.T) {
	r, _ := newGateRig(t)
	id := r.mustCreate(t, orderAPIOnly, productAPI)
	if err := r.provs.ActivateProvisioning(actorCtx("x"), tenantA, id, "CALLER-REF", ""); !errors.Is(err, ucprov.ErrAPIFulfilmentRequired) {
		t.Fatalf("generic provisioning ACTIVATE: %v", err)
	}
	wantBlocked(t, r, orderAPIOnly, "after a refused caller activation")
	if p := r.prov(id); p.ProviderRef != "" {
		t.Fatalf("caller reference stored: %q", p.ProviderRef)
	}
}

// ─── Failed provisioning ─────────────────────────────────────────────────────

func TestFailedProvisioningBlocksUntilTheProductIsFulfilledAgain(t *testing.T) {
	r, g := newGateRig(t)
	first := r.mustCreate(t, orderAPIOnly, productAPI)
	if err := r.provs.FailProvisioning(actorCtx("x"), tenantA, first, "synthetic failure"); err != nil {
		t.Fatalf("fail: %v", err)
	}
	wantBlocked(t, r, orderAPIOnly, "only a FAILED record")

	g.res = completedAPI
	retry := r.mustCreate(t, orderAPIOnly, productAPI)
	r.start(t, retry)
	if err := r.activate(orderAPIOnly); err != nil {
		t.Fatalf("after a successful retry: %v", err)
	}
}

// ─── Missing, unclassified and inconsistent fulfilment ───────────────────────

func TestUnclassifiedProductOnTheOrderBlocksActivation(t *testing.T) {
	r, g := newGateRig(t)
	g.res = completedAPI
	// orderID carries productAPI, productManual and productUnclassified.
	apiID := r.mustCreate(t, orderID, productAPI)
	manualID := r.mustCreate(t, orderID, productManual)
	r.start(t, apiID)
	r.start(t, manualID)
	r.completeManual(t, orderID, manualID)
	wantBlocked(t, r, orderID, "an unclassified product remains")
}

func TestOrderWithoutProductsCannotBeActivated(t *testing.T) {
	r, _ := newGateRig(t)
	wantBlocked(t, r, orderNoItems, "no order items")
}

// fulfilled builds a fully fulfilled single-product order, then lets mutate
// corrupt one fact, and expects activation to be refused.
func TestInconsistentFulfilmentBlocksActivation(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(r *routingRig, provID string)
	}{
		{"record not created under a product route", func(r *routingRig, id string) {
			r.db.mu.Lock()
			p := r.db.provs[id]
			p.RoutingPolicyID = ""
			r.db.provs[id] = p
			r.db.mu.Unlock()
		}},
		{"record on a different route than the registered one", func(r *routingRig, _ string) {
			r.routes.policies[0].Status = fulfilmentroute.StatusRetired
			r.routes.register(fulfilmentroute.Policy{TenantID: tenantA, BrandID: brandX, ProductID: productAPI,
				FulfilmentRoute: provisioning.RouteManual, SupplierCode: supplierManual, ManualTaskType: domain.TypeMobileActivation})
		}},
		{"record of another brand", func(r *routingRig, id string) {
			r.db.mu.Lock()
			p := r.db.provs[id]
			p.BrandID = brandY
			r.db.provs[id] = p
			r.db.mu.Unlock()
		}},
		{"ACTIVATED without a provider reference", func(r *routingRig, id string) {
			r.db.mu.Lock()
			p := r.db.provs[id]
			p.ProviderRef = ""
			r.db.provs[id] = p
			r.db.mu.Unlock()
		}},
		{"suspended after activation", func(r *routingRig, id string) {
			if err := r.provs.SuspendProvisioning(actorCtx("x"), tenantA, id, "synthetic"); err != nil {
				panic(err)
			}
		}},
		{"a second live record for the product", func(r *routingRig, id string) {
			r.db.mu.Lock()
			p := r.db.provs[id]
			p.ProvisioningID = "00000000-0000-4000-8000-00000000ffff"
			r.db.provs[p.ProvisioningID] = p
			r.db.mu.Unlock()
		}},
		{"a record for a product not on the order", func(r *routingRig, id string) {
			r.db.mu.Lock()
			p := r.db.provs[id]
			p.ProvisioningID = "00000000-0000-4000-8000-00000000fffe"
			p.ProductID = productManual
			r.db.provs[p.ProvisioningID] = p
			r.db.mu.Unlock()
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, g := newGateRig(t)
			g.res = completedAPI
			id := r.mustCreate(t, orderAPIOnly, productAPI)
			r.start(t, id)
			c.mutate(r, id)
			wantBlocked(t, r, orderAPIOnly, c.name)
		})
	}
}

// A MANUAL record marked ACTIVATED without a completed task (e.g. written by
// some other path) does not count as fulfilled.
func TestManualRecordWithoutACompletedTaskBlocksActivation(t *testing.T) {
	r, _ := newGateRig(t)
	id := r.mustCreate(t, orderManualOnly, productManual)
	r.db.mu.Lock()
	p := r.db.provs[id]
	p.Status, p.ProviderRef, p.Version = provisioning.StatusActivated, "FORGED-REF", p.Version+2
	r.db.provs[id] = p
	r.db.mu.Unlock()
	wantBlocked(t, r, orderManualOnly, "no task")

	// A task that was cancelled rather than completed does not count either.
	r.db.mu.Lock()
	r.db.tasks["0000000a-0000-4000-8000-00000000ffff"] = domain.Task{
		TaskID: "0000000a-0000-4000-8000-00000000ffff", TenantID: tenantA, BrandID: brandX, OrderID: orderManualOnly,
		ProvisioningID: id, SupplierCode: supplierManual, TaskType: domain.TypeMobileActivation,
		Status: domain.StatusCancelled, Version: 2,
	}
	r.db.mu.Unlock()
	wantBlocked(t, r, orderManualOnly, "cancelled task")
}

// ─── Fail closed and unchanged brands ────────────────────────────────────────

func TestActivationFailsClosedWhenTheGateCannotDecide(t *testing.T) {
	r, _ := newGateRig(t)
	r.routes.err = errors.New("synthetic db down")
	if err := r.activate(orderAPIOnly); !errors.Is(err, fulfilmentroute.ErrRoutingUnavailable) {
		t.Fatalf("policy store down: %v", err)
	}

	db := newMemDB()
	store := manualtask.Store{Tasks: memTasks{db}, Outbox: memOutbox{db}}
	orders := ucorder.WithFulfilmentGate(
		ucorder.WithSellability(ucorder.NewOrderUsecaseWithManualTasks(store, memOrders{db}, nil, memOutbox{db}, memTx{db}), allowSellable{}), &fulfilmentgate.Gate{})
	db.orders[orderBrandY] = order.Order{OrderID: orderBrandY, TenantID: tenantA, BrandID: brandY, Status: order.StatusProvisioning, Version: 1}
	if err := orders.ActivateOrder(actorCtx("x"), tenantA, orderBrandY); !errors.Is(err, fulfilmentroute.ErrRoutingUnavailable) {
		t.Fatalf("gate without repositories: %v", err)
	}
	if db.orders[orderBrandY].Status != order.StatusProvisioning {
		t.Fatal("order activated")
	}
}

func TestNonEnrolledBrandOrderActivationIsUnchanged(t *testing.T) {
	r, _ := newGateRig(t)
	// Brand Y is not enrolled: its order activates with no provisioning at all,
	// exactly as before issue #70.
	if err := r.activate(orderBrandY); err != nil {
		t.Fatalf("non-enrolled activation: %v", err)
	}
	if s := r.orderStatus(orderBrandY); s != order.StatusActive {
		t.Fatalf("order = %s", s)
	}

	// A non-enrolled manual completion still activates its order.
	r2, _ := newGateRig(t)
	p, err := r2.create(tenantA, brandY, orderBrandY, productUnclassified, provisioning.RouteManual, "SYNTH_LEGACY")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	r2.start(t, p.ProvisioningID)
	tasks, _ := memTasks{r2.db}.ListByOrder(context.Background(), tenantA, orderBrandY)
	scopeY := manualtask.Scope{TenantID: tenantA, BrandID: brandY}
	if _, err := r2.queue.Claim(context.Background(), scopeY, tasks[0].TaskID, operator); err != nil {
		t.Fatalf("claim: %v", err)
	}
	if _, err := r2.queue.Complete(context.Background(), scopeY, tasks[0].TaskID, operator,
		manualtask.CompleteInput{ProviderReference: "SYNTH-LEGACY-REF", NetworkIdentity: "000000000002"}); err != nil {
		t.Fatalf("complete: %v", err)
	}
	if s := r2.orderStatus(orderBrandY); s != order.StatusActive {
		t.Fatalf("non-enrolled manual completion: order = %s, want ACTIVE", s)
	}
}
