package order

import (
	"context"
	"errors"
	"testing"

	"zoikonex/order-management-provisioning/internal/domain/order"
	"zoikonex/order-management-provisioning/internal/domain/orderitem"
)

// Cross-tenant regression tests. Tenant A owns ord_a, with one item. Tenant B is
// a different, authenticated tenant that knows A's order id. B must not be able
// to read, change, or add to anything of A's, and A's own workflows keep working.

const (
	tenantA = "tn_a"
	tenantB = "tn_b"
)

func isolationFixture() (*fakeOrderRepo, *fakeOrderItemRepo, *fakeOutboxRepo, OrderUsecase) {
	repo := newFakeOrderRepo()
	repo.orders["ord_a"] = &order.Order{OrderID: "ord_a", TenantID: tenantA, Status: order.StatusPending, Version: 1}
	items := newFakeOrderItemRepo()
	items.items["item_a"] = &orderitem.OrderItem{OrderItemID: "item_a", OrderID: "ord_a", TenantID: tenantA, Quantity: 1}
	outbox := &fakeOutboxRepo{}
	return repo, items, outbox, WithSellability(NewOrderUsecase(repo, items, outbox, &fakeTxManager{}, validOwnership()), allowSellable{})
}

func TestTenantBCannotReadTenantAsOrder(t *testing.T) {
	_, _, _, uc := isolationFixture()

	got, err := uc.GetOrder(context.Background(), tenantB, "ord_a")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != nil {
		t.Fatalf("tenant B read tenant A's order: %+v", got)
	}
}

func TestTenantBCannotChangeTenantAsOrder(t *testing.T) {
	transitions := map[string]func(OrderUsecase) error{
		"validate": func(uc OrderUsecase) error { return uc.ValidateOrder(context.Background(), tenantB, "ord_a") },
		"confirm":  func(uc OrderUsecase) error { return uc.ConfirmOrder(context.Background(), tenantB, "ord_a") },
		"cancel":   func(uc OrderUsecase) error { return uc.CancelOrder(context.Background(), tenantB, "ord_a", "x") },
		"fail":     func(uc OrderUsecase) error { return uc.FailOrder(context.Background(), tenantB, "ord_a", "x") },
	}
	for name, transition := range transitions {
		t.Run(name, func(t *testing.T) {
			repo, _, outbox, uc := isolationFixture()

			if err := transition(uc); err == nil || err.Error() != "order not found" {
				t.Fatalf("expected order not found, got %v", err)
			}
			if repo.updateCalls != 0 || repo.orders["ord_a"].Status != order.StatusPending {
				t.Fatalf("tenant A's order was modified by tenant B (status %s, updates %d)", repo.orders["ord_a"].Status, repo.updateCalls)
			}
			if len(outbox.messages) != 0 {
				t.Fatalf("an event was emitted for tenant B's refused change")
			}
		})
	}
}

func TestTenantBCannotAddAnItemToTenantAsOrder(t *testing.T) {
	_, items, outbox, uc := isolationFixture()

	_, err := uc.AddOrderItem(context.Background(),
		tenantB, "item_b", "ord_a", "prod_1", "", "cat_v1", "USD", "cor", "trace", 1, 100)
	if !errors.Is(err, ErrOrderNotFound) {
		t.Fatalf("expected ErrOrderNotFound, got %v", err)
	}
	if _, written := items.items["item_b"]; written || len(items.items) != 1 {
		t.Fatalf("tenant B wrote an item onto tenant A's order")
	}
	if len(outbox.messages) != 0 {
		t.Fatalf("an event was emitted for a refused item write")
	}
}

func TestTenantBCannotListTenantAsOrderItems(t *testing.T) {
	_, _, _, uc := isolationFixture()

	got, err := uc.ListOrderItems(context.Background(), tenantB, "ord_a")
	if !errors.Is(err, ErrOrderNotFound) {
		t.Fatalf("expected ErrOrderNotFound, got %v", err)
	}
	if got != nil {
		t.Fatalf("tenant B received tenant A's items: %+v", got)
	}
}

// The item query is filtered on the item's own tenant_id, not only through the
// parent-order check. An item row carrying a different tenant on A's order is not
// returned to A.
func TestOrderItemListIsFilteredOnTheItemsOwnTenant(t *testing.T) {
	_, items, _, uc := isolationFixture()
	items.items["item_stray"] = &orderitem.OrderItem{OrderItemID: "item_stray", OrderID: "ord_a", TenantID: tenantB}

	got, err := uc.ListOrderItems(context.Background(), tenantA, "ord_a")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 1 || got[0].OrderItemID != "item_a" {
		t.Fatalf("expected only tenant A's item_a, got %+v", got)
	}
}

func TestOrderItemCallsWithoutATenantAreRefused(t *testing.T) {
	repo, items, outbox, uc := isolationFixture()

	if _, err := uc.AddOrderItem(context.Background(),
		"", "item_x", "ord_a", "prod_1", "", "cat_v1", "USD", "cor", "trace", 1, 100); !errors.Is(err, ErrMissingTenant) {
		t.Fatalf("AddOrderItem: expected ErrMissingTenant, got %v", err)
	}
	if got, err := uc.ListOrderItems(context.Background(), "", "ord_a"); !errors.Is(err, ErrMissingTenant) || got != nil {
		t.Fatalf("ListOrderItems: expected ErrMissingTenant and no items, got %v, %+v", err, got)
	}
	if len(items.items) != 1 || len(outbox.messages) != 0 || repo.updateCalls != 0 {
		t.Fatalf("a tenantless call changed state")
	}
}

func TestSameTenantOrderItemWorkflowStillWorks(t *testing.T) {
	_, items, outbox, uc := isolationFixture()

	created, err := uc.AddOrderItem(context.Background(),
		tenantA, "item_a2", "ord_a", "prod_2", "", "cat_v1", "USD", "cor", "trace", 3, 900)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if created.TenantID != tenantA || items.items["item_a2"].TenantID != tenantA {
		t.Fatalf("item not stored under tenant A")
	}
	if len(outbox.messages) != 1 {
		t.Fatalf("expected one ordering.order_item.created.v1 event, got %d", len(outbox.messages))
	}

	got, err := uc.ListOrderItems(context.Background(), tenantA, "ord_a")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected tenant A's 2 items, got %d", len(got))
	}
}
