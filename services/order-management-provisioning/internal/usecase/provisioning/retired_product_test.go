package provisioning

import (
	"context"
	"testing"

	"zoikonex/order-management-provisioning/internal/catalogue"
)

// Issue #230 regression: the ACTIVE-only rule is for new order items only. A
// product retired after its order was accepted is still provisioned.

// retiredCatalogue is sellable but not orderable, like a RETIRED product.
type retiredCatalogue struct{ orderableAsked int }

func (*retiredCatalogue) CheckSellable(context.Context, string, string) error { return nil }
func (r *retiredCatalogue) CheckOrderable(context.Context, string, string) error {
	r.orderableAsked++
	return catalogue.ErrNotActive
}

func TestRetiredProductIsProvisionedForAnAcceptedOrder(t *testing.T) {
	cat := &retiredCatalogue{}
	repo, ob := newFakeProvisioningRepo(), &fakeOutboxRepo{}
	uc := WithSellability(NewProvisioningUsecase(repo, newFakeSIMRepo(), ob, &fakeTxManager{},
		ordersOwnedBy("tn_1", "ord_1"), &fakeSubscriberOwnershipLookup{}), cat)
	if _, err := uc.CreateProvisioningRecord(context.Background(), "prov_1", "ord_1", "tn_1", "brand_1",
		"cust_1", "acc_1", "sub", "prod_retired", "", "MOBILE_VOICE", "GB", "cor", "trace"); err != nil {
		t.Fatalf("provisioning a retired product of an accepted order: %v", err)
	}
	if len(repo.records) != 1 {
		t.Fatal("record not written")
	}
	if cat.orderableAsked != 0 {
		t.Fatal("provisioning applied the new-order-item status rule")
	}
}
