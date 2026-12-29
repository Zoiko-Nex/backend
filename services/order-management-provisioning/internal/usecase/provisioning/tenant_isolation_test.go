package provisioning

import (
	"context"
	"errors"
	"testing"

	"zoikonex/order-management-provisioning/internal/domain/order"
)

// Cross-tenant regression tests for CreateProvisioningRecord. ord_a belongs to
// tenant tn_a. Before the fix, the usecase never loaded the order, so any tenant
// could create a provisioning record pointing at another tenant's order id.

func createFor(uc ProvisioningUsecase, tenantID, orderID string) error {
	_, err := uc.CreateProvisioningRecord(context.Background(),
		"prov_x", orderID, tenantID, "brand", "cust_1", "acc_1", "sub",
		"prod", "net", "MOBILE_VOICE", "US", "cor", "trace")
	return err
}

func TestTenantBCannotProvisionTenantAsOrder(t *testing.T) {
	provRepo, outbox := newFakeProvisioningRepo(), &fakeOutboxRepo{}
	uc := WithSellability(NewProvisioningUsecase(provRepo, newFakeSIMRepo(), outbox, &fakeTxManager{}, ordersOwnedBy("tn_a", "ord_a")), allowSellable{})

	if err := createFor(uc, "tn_b", "ord_a"); !errors.Is(err, ErrOrderNotFound) {
		t.Fatalf("expected ErrOrderNotFound, got %v", err)
	}
	if len(provRepo.records) != 0 || len(outbox.messages) != 0 {
		t.Fatalf("a provisioning record or event was written for another tenant's order")
	}
}

func TestProvisioningForAnUnknownOrderIsRefused(t *testing.T) {
	provRepo := newFakeProvisioningRepo()
	uc := WithSellability(NewProvisioningUsecase(provRepo, newFakeSIMRepo(), &fakeOutboxRepo{}, &fakeTxManager{}, ordersOwnedBy("tn_a", "ord_a"), &fakeSubscriberOwnershipLookup{}), allowSellable{})

	if err := createFor(uc, "tn_a", "ord_missing"); !errors.Is(err, ErrOrderNotFound) {
		t.Fatalf("expected ErrOrderNotFound, got %v", err)
	}
	if len(provRepo.records) != 0 {
		t.Fatalf("record written for an order that does not exist")
	}
}

func TestProvisioningWithoutTenantOrOrderLookupFailsClosed(t *testing.T) {
	provRepo := newFakeProvisioningRepo()
	orders := ordersOwnedBy("tn_a", "ord_a")

	uc := WithSellability(NewProvisioningUsecase(provRepo, newFakeSIMRepo(), &fakeOutboxRepo{}, &fakeTxManager{}, orders), allowSellable{})
	if err := createFor(uc, "", "ord_a"); !errors.Is(err, ErrMissingTenant) {
		t.Fatalf("missing tenant: expected ErrMissingTenant, got %v", err)
	}
	if orders.calls != 0 {
		t.Fatalf("order lookup ran for a tenantless call")
	}

	noLookup := WithSellability(NewProvisioningUsecase(provRepo, newFakeSIMRepo(), &fakeOutboxRepo{}, &fakeTxManager{}, nil), allowSellable{})
	if err := createFor(noLookup, "tn_a", "ord_a"); !errors.Is(err, ErrNoOrderLookup) {
		t.Fatalf("nil lookup: expected ErrNoOrderLookup, got %v", err)
	}
	if len(provRepo.records) != 0 {
		t.Fatalf("record written without an ownership check")
	}
}

func TestSameTenantProvisioningStillWorks(t *testing.T) {
	provRepo := newFakeProvisioningRepo()
	uc := WithSellability(NewProvisioningUsecase(provRepo, newFakeSIMRepo(), &fakeOutboxRepo{}, &fakeTxManager{}, ordersOwnedBy("tn_a", "ord_a"), &fakeSubscriberOwnershipLookup{}), allowSellable{})

	if err := createFor(uc, "tn_a", "ord_a"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(provRepo.records) != 1 {
		t.Fatalf("expected one record, got %d", len(provRepo.records))
	}
	for _, p := range provRepo.records {
		if p.TenantID != "tn_a" || p.OrderID != "ord_a" {
			t.Fatalf("record stored as %s/%s, want tn_a/ord_a", p.TenantID, p.OrderID)
		}
	}
}

// The customer and account supplied for provisioning must be the ones recorded on
// the tenant-verified order (cust_1 / acc_1 in the fixture). A mismatch, including
// a customer or account taken from another of the caller's own orders, writes no
// record and emits no event.
func TestProvisioningRejectsACustomerOrAccountThatIsNotTheOrders(t *testing.T) {
	cases := map[string]struct{ customer, account string }{
		"other customer":         {"cust_other", "acc_1"},
		"other account":          {"cust_1", "acc_other"},
		"both swapped":           {"acc_1", "cust_1"},
		"empty customer":         {"", "acc_1"},
		"empty account":          {"cust_1", ""},
		"customer and account B": {"cust_b", "acc_b"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			provRepo, outbox := newFakeProvisioningRepo(), &fakeOutboxRepo{}
			uc := WithSellability(NewProvisioningUsecase(provRepo, newFakeSIMRepo(), outbox, &fakeTxManager{}, ordersOwnedBy("tn_a", "ord_a")), allowSellable{})

			_, err := uc.CreateProvisioningRecord(context.Background(),
				"prov_x", "ord_a", "tn_a", "brand", tc.customer, tc.account, "sub",
				"prod", "net", "MOBILE_VOICE", "US", "cor", "trace")
			if !errors.Is(err, ErrOrderPartyMismatch) {
				t.Fatalf("expected ErrOrderPartyMismatch, got %v", err)
			}
			if len(provRepo.records) != 0 {
				t.Fatalf("a provisioning record was written: %+v", provRepo.records)
			}
			if len(outbox.messages) != 0 {
				t.Fatalf("an outbox event was written: %+v", outbox.messages)
			}
		})
	}
}

// UUIDs are case-insensitive, so the comparison is too: the same customer and
// account in upper case is accepted.
func TestProvisioningPartyMatchIsCaseInsensitive(t *testing.T) {
	orders := &fakeOrderLookup{orders: map[string]*order.Order{
		"ord_a": {OrderID: "ord_a", TenantID: "tn_a", SubscriberID: "sub",
			CustomerID: "cc000001-0000-4000-8000-000000000001", AccountID: "ac000001-0000-4000-8000-000000000001"},
	}}
	provRepo := newFakeProvisioningRepo()
	uc := WithSellability(NewProvisioningUsecase(provRepo, newFakeSIMRepo(), &fakeOutboxRepo{}, &fakeTxManager{}, orders, &fakeSubscriberOwnershipLookup{}), allowSellable{})

	_, err := uc.CreateProvisioningRecord(context.Background(),
		"prov_x", "ord_a", "tn_a", "brand", "CC000001-0000-4000-8000-000000000001", "AC000001-0000-4000-8000-000000000001", "sub",
		"prod", "net", "MOBILE_VOICE", "US", "cor", "trace")
	if err != nil || len(provRepo.records) != 1 {
		t.Fatalf("expected the record to be created, got %v (%d records)", err, len(provRepo.records))
	}
}

func TestProvisioningSubscriberOwnershipIsRequired(t *testing.T) {
	tests := []struct {
		name       string
		orderSub   string
		lookup     *fakeSubscriberOwnershipLookup
		wantErr    error
		wantRecord bool
	}{
		{name: "valid subscriber for tenant and order", orderSub: "sub", lookup: &fakeSubscriberOwnershipLookup{}, wantRecord: true},
		{name: "subscriber belongs to another tenant", orderSub: "sub", lookup: &fakeSubscriberOwnershipLookup{err: ErrSubscriberNotOwned}, wantErr: ErrSubscriberNotOwned},
		{name: "subscriber not associated with order", orderSub: "other", lookup: &fakeSubscriberOwnershipLookup{}, wantErr: ErrSubscriberOrderMismatch},
		{name: "unknown subscriber", orderSub: "sub", lookup: &fakeSubscriberOwnershipLookup{err: ErrSubscriberNotOwned}, wantErr: ErrSubscriberNotOwned},
		{name: "missing ownership lookup", orderSub: "sub", wantErr: ErrNoSubscriberOwnershipLookup},
		{name: "ownership lookup unavailable", orderSub: "sub", lookup: &fakeSubscriberOwnershipLookup{err: errors.New("subscriber service unavailable")}, wantErr: ErrNoSubscriberOwnershipLookup},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			provRepo, outbox := newFakeProvisioningRepo(), &fakeOutboxRepo{}
			orders := ordersOwnedBy("tn_a", "ord_a")
			orders.orders["ord_a"].SubscriberID = tt.orderSub
			var uc ProvisioningUsecase
			if tt.lookup == nil {
				uc = WithSellability(NewProvisioningUsecase(provRepo, newFakeSIMRepo(), outbox, &fakeTxManager{}, orders), allowSellable{})
			} else {
				uc = WithSellability(NewProvisioningUsecase(provRepo, newFakeSIMRepo(), outbox, &fakeTxManager{}, orders, tt.lookup), allowSellable{})
			}

			_, err := uc.CreateProvisioningRecord(context.Background(), "prov_x", "ord_a", "tn_a", "brand", "cust_1", "acc_1", "sub", "prod", "net", "MOBILE_VOICE", "US", "cor", "trace")
			if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Fatalf("expected %v, got %v", tt.wantErr, err)
			}
			if tt.wantErr == nil && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tt.wantRecord {
				if len(provRepo.records) != 1 || len(outbox.messages) != 1 {
					t.Fatalf("valid subscriber should create one record and outbox event; got %d/%d", len(provRepo.records), len(outbox.messages))
				}
				if tt.lookup.calls != 1 || tt.lookup.tenantID != "tn_a" || tt.lookup.subscriberID != "sub" || tt.lookup.customerID != "cust_1" || tt.lookup.accountID != "acc_1" {
					t.Fatalf("ownership lookup received wrong relationship: %+v", tt.lookup)
				}
				return
			}
			if len(provRepo.records) != 0 || len(outbox.messages) != 0 {
				t.Fatalf("rejected request wrote %d records and %d outbox events", len(provRepo.records), len(outbox.messages))
			}
		})
	}
}
