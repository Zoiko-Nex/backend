package provisioning

import (
	"context"
	"errors"
	"testing"

	"zoikonex/order-management-provisioning/internal/domain/order"
	"zoikonex/order-management-provisioning/internal/domain/sim"
)

// SIM ASSIGN ownership regression tests. AssignSIM used to write whatever
// customer, account, subscriber and order ids the caller sent onto the SIM. It
// now applies the same order-ownership rule as CreateProvisioningRecord
// (validateOrderParties). Every rejection must leave the SIM untouched: no
// repository update and no outbox event.
//
// Fixture: tn_a owns sim_a, ord_a (cust_1/acc_1/sub) and ord_nosub (cust_1/acc_1,
// no subscriber). tn_b owns sim_b and ord_b.

func simAssignFixture() (*fakeSIMRepo, *fakeOrderLookup) {
	simRepo := newFakeSIMRepo()
	simRepo.sims["sim_a"] = &sim.SIMRecord{SIMID: "sim_a", TenantID: "tn_a", Status: sim.StatusInventory, Version: 1}
	simRepo.sims["sim_b"] = &sim.SIMRecord{SIMID: "sim_b", TenantID: "tn_b", Status: sim.StatusInventory, Version: 1}
	orders := &fakeOrderLookup{orders: map[string]*order.Order{
		"ord_a":     {OrderID: "ord_a", TenantID: "tn_a", CustomerID: "cust_1", AccountID: "acc_1", SubscriberID: "sub"},
		"ord_nosub": {OrderID: "ord_nosub", TenantID: "tn_a", CustomerID: "cust_1", AccountID: "acc_1"},
		"ord_b":     {OrderID: "ord_b", TenantID: "tn_b", CustomerID: "cust_b", AccountID: "acc_b", SubscriberID: "sub_b"},
	}}
	return simRepo, orders
}

type simAssignCall struct{ tenant, sim, customer, account, subscriber, order string }

func TestAssignSIMRejectsUnownedReferencesAndPersistsNothing(t *testing.T) {
	valid := simAssignCall{"tn_a", "sim_a", "cust_1", "acc_1", "sub", "ord_a"}
	with := func(f func(*simAssignCall)) simAssignCall { c := valid; f(&c); return c }

	cases := []struct {
		name        string
		call        simAssignCall
		nilOrders   bool
		orderErr    error
		subscribers SubscriberOwnershipLookup
		wantErr     error
	}{
		{name: "cross-tenant order", call: with(func(c *simAssignCall) {
			c.order = "ord_b"
			c.customer = "cust_b"
			c.account = "acc_b"
			c.subscriber = "sub_b"
		}),
			subscribers: &fakeSubscriberOwnershipLookup{}, wantErr: ErrOrderNotFound},
		{name: "missing order", call: with(func(c *simAssignCall) { c.order = "ord_missing" }),
			subscribers: &fakeSubscriberOwnershipLookup{}, wantErr: ErrOrderNotFound},
		{name: "no order id", call: with(func(c *simAssignCall) { c.order = "" }),
			subscribers: &fakeSubscriberOwnershipLookup{}, wantErr: ErrSIMAssignmentRequiresOrder},
		{name: "customer mismatch", call: with(func(c *simAssignCall) { c.customer = "cust_other" }),
			subscribers: &fakeSubscriberOwnershipLookup{}, wantErr: ErrOrderPartyMismatch},
		{name: "account mismatch", call: with(func(c *simAssignCall) { c.account = "acc_other" }),
			subscribers: &fakeSubscriberOwnershipLookup{}, wantErr: ErrOrderPartyMismatch},
		{name: "subscriber mismatch", call: with(func(c *simAssignCall) { c.subscriber = "sub_other" }),
			subscribers: &fakeSubscriberOwnershipLookup{}, wantErr: ErrSubscriberOrderMismatch},
		{name: "subscriber omitted but order has one", call: with(func(c *simAssignCall) { c.subscriber = "" }),
			subscribers: &fakeSubscriberOwnershipLookup{}, wantErr: ErrSubscriberOrderMismatch},
		{name: "subscriber not owned per authoritative lookup", call: valid,
			subscribers: &fakeSubscriberOwnershipLookup{err: ErrSubscriberNotOwned}, wantErr: ErrSubscriberNotOwned},
		{name: "subscriber ownership lookup not configured", call: valid,
			subscribers: nil, wantErr: ErrNoSubscriberOwnershipLookup},
		{name: "subscriber ownership lookup unavailable", call: valid,
			subscribers: &fakeSubscriberOwnershipLookup{err: errors.New("subscriber owner unreachable")}, wantErr: ErrNoSubscriberOwnershipLookup},
		{name: "order lookup unavailable", call: valid, orderErr: errors.New("order store unavailable"),
			subscribers: &fakeSubscriberOwnershipLookup{}},
		{name: "no order lookup configured", call: valid, nilOrders: true,
			subscribers: &fakeSubscriberOwnershipLookup{}, wantErr: ErrNoOrderLookup},
		{name: "missing tenant", call: with(func(c *simAssignCall) { c.tenant = "" }),
			subscribers: &fakeSubscriberOwnershipLookup{}, wantErr: ErrMissingTenant},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			simRepo, orders := simAssignFixture()
			orders.err = tc.orderErr
			var lookup OrderLookup = orders
			if tc.nilOrders {
				lookup = nil
			}
			outbox := &fakeOutboxRepo{}
			uc := WithSellability(NewProvisioningUsecase(newFakeProvisioningRepo(), simRepo, outbox, &fakeTxManager{}, lookup, tc.subscribers), allowSellable{})

			c := tc.call
			err := uc.AssignSIM(context.Background(), c.tenant, c.sim, c.customer, c.account, c.subscriber, c.order)
			want := tc.wantErr
			if want == nil {
				want = tc.orderErr
			}
			if !errors.Is(err, want) {
				t.Fatalf("expected %v, got %v", want, err)
			}
			assertSIMUntouched(t, simRepo, outbox, "sim_a", "tn_a")
		})
	}
}

// Another tenant's SIM is not found, even with a valid order of the caller's.
func TestAssignSIMRejectsAnotherTenantsSIM(t *testing.T) {
	simRepo, orders := simAssignFixture()
	outbox := &fakeOutboxRepo{}
	uc := WithSellability(NewProvisioningUsecase(newFakeProvisioningRepo(), simRepo, outbox, &fakeTxManager{}, orders, &fakeSubscriberOwnershipLookup{}), allowSellable{})

	if err := uc.AssignSIM(context.Background(), "tn_a", "sim_b", "cust_1", "acc_1", "sub", "ord_a"); err == nil {
		t.Fatal("expected tenant A to be refused tenant B's SIM")
	}
	assertSIMUntouched(t, simRepo, outbox, "sim_b", "tn_b")
}

func TestAssignSIMSameTenantStillWorks(t *testing.T) {
	t.Run("with a subscriber the authoritative lookup accepts", func(t *testing.T) {
		simRepo, orders := simAssignFixture()
		outbox := &fakeOutboxRepo{}
		subs := &fakeSubscriberOwnershipLookup{}
		uc := WithSellability(NewProvisioningUsecase(newFakeProvisioningRepo(), simRepo, outbox, &fakeTxManager{}, orders, subs), allowSellable{})

		// Upper-case ids are the same UUIDs; the comparison is case-insensitive.
		if err := uc.AssignSIM(context.Background(), "tn_a", "sim_a", "CUST_1", "acc_1", "sub", "ord_a"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertSIMAssigned(t, simRepo, outbox, "CUST_1", "acc_1", "sub", "ord_a")
		if subs.calls != 1 || subs.tenantID != "tn_a" || subs.subscriberID != "sub" {
			t.Errorf("subscriber lookup not consulted as expected: %+v", subs)
		}
	})

	t.Run("without a subscriber when the order has none", func(t *testing.T) {
		simRepo, orders := simAssignFixture()
		outbox := &fakeOutboxRepo{}
		// No subscriber lookup is configured, as in production today: an
		// assignment that carries no subscriber does not need one.
		uc := WithSellability(NewProvisioningUsecase(newFakeProvisioningRepo(), simRepo, outbox, &fakeTxManager{}, orders), allowSellable{})

		if err := uc.AssignSIM(context.Background(), "tn_a", "sim_a", "cust_1", "acc_1", "", "ord_nosub"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertSIMAssigned(t, simRepo, outbox, "cust_1", "acc_1", "", "ord_nosub")
	})
}

func assertSIMUntouched(t *testing.T, simRepo *fakeSIMRepo, outbox *fakeOutboxRepo, simID, tenantID string) {
	t.Helper()
	if simRepo.updateCalls != 0 {
		t.Errorf("SIM repository was updated %d time(s) on a rejected assignment", simRepo.updateCalls)
	}
	if len(outbox.messages) != 0 {
		t.Errorf("rejected assignment wrote %d outbox event(s)", len(outbox.messages))
	}
	s, _ := simRepo.GetByID(context.Background(), tenantID, simID)
	if s == nil || s.Status != sim.StatusInventory || s.AssignedCustomerID != "" || s.AssignedAccountID != "" ||
		s.AssignedSubscriberID != "" || s.OrderID != "" {
		t.Errorf("stored SIM changed on a rejected assignment: %+v", s)
	}
}

func assertSIMAssigned(t *testing.T, simRepo *fakeSIMRepo, outbox *fakeOutboxRepo, customer, account, subscriber, orderID string) {
	t.Helper()
	s, _ := simRepo.GetByID(context.Background(), "tn_a", "sim_a")
	if s == nil || s.Status != sim.StatusAssigned {
		t.Fatalf("expected sim_a ASSIGNED, got %+v", s)
	}
	if s.AssignedCustomerID != customer || s.AssignedAccountID != account || s.AssignedSubscriberID != subscriber || s.OrderID != orderID {
		t.Errorf("assignment fields not recorded: %+v", s)
	}
	if len(outbox.messages) != 1 || outbox.messages[0].EventType != "sim.record.assigned.v1" {
		t.Errorf("expected one sim.record.assigned.v1 outbox event, got %+v", outbox.messages)
	}
}
