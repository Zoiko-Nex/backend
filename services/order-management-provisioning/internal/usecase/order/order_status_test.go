package order

import (
	"context"
	"errors"
	"testing"

	"zoikonex/order-management-provisioning/internal/catalogue"
)

// Issue #230: a new order item is created only for an ACTIVE product.
// Synthetic identifiers only.

func TestAddOrderItemRequiresActiveProduct(t *testing.T) {
	for _, status := range []string{"DRAFT", "REVIEW", "SUSPENDED", "RETIRED"} {
		cat := &fakeCatalogue{sellable: map[string]bool{"tn_1|prod_ok": true}, status: map[string]string{"tn_1|prod_ok": status}}
		uc, items, ob := gatedOrderUC(cat)
		_, err := uc.AddOrderItem(context.Background(), "tn_1", "item_1", "ord_1", "prod_ok", "", "cat_v1", "GBP", "", "", 1, 500)
		if !errors.Is(err, catalogue.ErrNotActive) {
			t.Fatalf("%s: err = %v, want ErrNotActive", status, err)
		}
		if len(items.items) != 0 || len(ob.messages) != 0 {
			t.Fatalf("%s: a refused item wrote something", status)
		}
	}
	cat := &fakeCatalogue{sellable: map[string]bool{"tn_1|prod_ok": true}, status: map[string]string{"tn_1|prod_ok": "ACTIVE"}}
	uc, items, _ := gatedOrderUC(cat)
	if _, err := uc.AddOrderItem(context.Background(), "tn_1", "item_1", "ord_1", "prod_ok", "", "cat_v1", "GBP", "", "", 1, 500); err != nil {
		t.Fatalf("ACTIVE: %v", err)
	}
	if len(items.items) != 1 {
		t.Fatal("ACTIVE product item not written")
	}
}

// sellableOnlyChecker cannot report status: a new item is refused.
type sellableOnlyChecker struct{}

func (sellableOnlyChecker) CheckSellable(context.Context, string, string) error { return nil }

func TestAddOrderItemRefusesCheckerWithoutStatus(t *testing.T) {
	uc, items, _ := gatedOrderUC(sellableOnlyChecker{})
	_, err := uc.AddOrderItem(context.Background(), "tn_1", "item_1", "ord_1", "prod_ok", "", "cat_v1", "GBP", "", "", 1, 500)
	if !errors.Is(err, catalogue.ErrSellabilityUnavailable) || len(items.items) != 0 {
		t.Fatalf("err = %v, items = %d", err, len(items.items))
	}
}
