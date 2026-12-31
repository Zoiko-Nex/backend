package order

import (
	"context"
	"errors"
	"testing"

	"zoikonex/order-management-provisioning/internal/catalogue"
	"zoikonex/order-management-provisioning/internal/domain/order"
)

// Issue #226: an order item is created only when the catalogue says its
// product is sellable. Synthetic identifiers only.

// fakeCatalogue answers like the catalogue: sellable products of a tenant,
// known-but-unsellable products, everything else unknown.
type fakeCatalogue struct {
	sellable, unsellable map[string]bool // tenant|product
	down                 bool
	asked                []string
	// status is the catalogue status of a sellable product (issue #230);
	// ACTIVE when not set.
	status map[string]string
}

// CheckOrderable is CheckSellable plus the ACTIVE-only rule (issue #230).
func (f *fakeCatalogue) CheckOrderable(ctx context.Context, tenantID, productID string) error {
	if err := f.CheckSellable(ctx, tenantID, productID); err != nil {
		return err
	}
	if s, ok := f.status[tenantID+"|"+productID]; ok && s != catalogue.ProductStatusActive {
		return catalogue.ErrNotActive
	}
	return nil
}

func (f *fakeCatalogue) CheckSellable(_ context.Context, tenantID, productID string) error {
	f.asked = append(f.asked, tenantID+"|"+productID)
	switch {
	case f.down:
		return catalogue.ErrSellabilityUnavailable
	case f.sellable[tenantID+"|"+productID]:
		return nil
	case f.unsellable[tenantID+"|"+productID]:
		return catalogue.ErrNotSellable
	}
	return catalogue.ErrNotInCatalogue
}

func gatedOrderUC(c catalogue.SellabilityChecker) (OrderUsecase, *fakeOrderItemRepo, *fakeOutboxRepo) {
	repo := newFakeOrderRepo()
	repo.orders["ord_1"] = &order.Order{OrderID: "ord_1", TenantID: "tn_1", Status: order.StatusPending}
	items, ob := newFakeOrderItemRepo(), &fakeOutboxRepo{}
	uc := NewOrderUsecase(repo, items, ob, &fakeTxManager{})
	if c != nil {
		uc = WithSellability(uc, c)
	}
	return uc, items, ob
}

func TestAddOrderItemSellabilityGate(t *testing.T) {
	cat := &fakeCatalogue{
		sellable:   map[string]bool{"tn_1|prod_ok": true},
		unsellable: map[string]bool{"tn_1|prod_voice_boost_500": true, "tn_1|prod_voice_boost_max": true},
	}
	cases := []struct {
		name    string
		checker catalogue.SellabilityChecker
		tenant  string
		product string
		want    error
	}{
		{"sellable product", cat, "tn_1", "prod_ok", nil},
		{"unmapped product", cat, "tn_1", "prod_voice_boost_500", catalogue.ErrNotSellable},
		{"unmapped product max", cat, "tn_1", "prod_voice_boost_max", catalogue.ErrNotSellable},
		{"manual DXT0001", cat, "tn_1", "DXT0001", catalogue.ErrNotInCatalogue},
		{"manual DXT0002", cat, "tn_1", "DXT0002", catalogue.ErrNotInCatalogue},
		{"another tenant's product", cat, "tn_2", "prod_ok", catalogue.ErrNotInCatalogue},
		{"catalogue down", &fakeCatalogue{down: true}, "tn_1", "prod_ok", catalogue.ErrSellabilityUnavailable},
		{"no checker configured", nil, "tn_1", "prod_ok", catalogue.ErrSellabilityUnavailable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			uc, items, ob := gatedOrderUC(c.checker)
			_, err := uc.AddOrderItem(context.Background(), c.tenant, "item_1", "ord_1", c.product, "offer_1", "cat_v1", "GBP", "cor", "trace", 1, 500)
			if c.want == nil {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if len(items.items) != 1 || len(ob.messages) != 1 {
					t.Fatal("a sellable item must be written with its event")
				}
				return
			}
			if !errors.Is(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
			if len(items.items) != 0 || len(ob.messages) != 0 {
				t.Fatal("a refused item must write nothing")
			}
		})
	}
}

func TestAddOrderItemAsksForTheCallersTenantAndProduct(t *testing.T) {
	cat := &fakeCatalogue{sellable: map[string]bool{"tn_1|prod_ok": true}}
	uc, _, _ := gatedOrderUC(cat)
	if _, err := uc.AddOrderItem(context.Background(), "tn_1", "item_1", "ord_1", "prod_ok", "", "cat_v1", "GBP", "", "", 1, 500); err != nil {
		t.Fatal(err)
	}
	if len(cat.asked) != 1 || cat.asked[0] != "tn_1|prod_ok" {
		t.Fatalf("asked %v", cat.asked)
	}
}

// The missing-tenant refusal and domain validation still come first.
func TestAddOrderItemEarlierRefusalsUnchanged(t *testing.T) {
	cat := &fakeCatalogue{}
	uc, _, _ := gatedOrderUC(cat)
	if _, err := uc.AddOrderItem(context.Background(), "", "i", "ord_1", "prod_ok", "", "c", "GBP", "", "", 1, 1); !errors.Is(err, ErrMissingTenant) {
		t.Fatalf("err = %v", err)
	}
	if _, err := uc.AddOrderItem(context.Background(), "tn_1", "i", "ord_1", "", "", "c", "GBP", "", "", 1, 1); err == nil {
		t.Fatal("empty product accepted")
	}
	if len(cat.asked) != 0 {
		t.Fatalf("catalogue asked %v", cat.asked)
	}
}
