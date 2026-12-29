package order

import (
	"context"
	"errors"
	"testing"

	"zoikonex/order-management-provisioning/internal/domain/order"
	"zoikonex/order-management-provisioning/internal/domain/orderitem"
)

func TestOrderUsecase_CreateOrder(t *testing.T) {
	t.Run("creates order and writes outbox event", func(t *testing.T) {
		repo := newFakeOrderRepo()
		itemRepo := newFakeOrderItemRepo()
		outboxRepo := &fakeOutboxRepo{}
		ownership := validOwnership()
		uc := WithSellability(NewOrderUsecase(repo, itemRepo, outboxRepo, &fakeTxManager{}, ownership), allowSellable{})

		created, err := uc.CreateOrder(context.Background(),
			"ord_1", "tn_1", "brand_1", "cust_1", "acc_1", "sub_1",
			order.TypeNewService, "cat_v1", "pol_v1", "US", "US", "USD",
			"cor_1", "trace_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if created.Status != order.StatusPending {
			t.Errorf("expected status %s, got %s", order.StatusPending, created.Status)
		}
		if !ownership.called || ownership.tenantID != "tn_1" || ownership.customerID != "cust_1" || ownership.accountID != "acc_1" {
			t.Fatalf("ownership lookup did not receive the authenticated tenant and requested IDs: %+v", ownership)
		}

		stored, _ := repo.GetByID(context.Background(), "tn_1", "ord_1")
		if stored == nil {
			t.Fatalf("expected order to be persisted")
		}
		if len(outboxRepo.messages) != 1 {
			t.Fatalf("expected 1 outbox message, got %d", len(outboxRepo.messages))
		}
		if outboxRepo.messages[0].EventType != "ordering.order.created.v1" {
			t.Errorf("unexpected event type %s", outboxRepo.messages[0].EventType)
		}
	})

	t.Run("invalid order type is rejected before persistence", func(t *testing.T) {
		repo := newFakeOrderRepo()
		itemRepo := newFakeOrderItemRepo()
		outboxRepo := &fakeOutboxRepo{}
		ownership := validOwnership()
		uc := WithSellability(NewOrderUsecase(repo, itemRepo, outboxRepo, &fakeTxManager{}, ownership), allowSellable{})

		_, err := uc.CreateOrder(context.Background(),
			"ord_1", "tn_1", "brand_1", "cust_1", "acc_1", "sub_1",
			"NOT_A_TYPE", "cat_v1", "pol_v1", "US", "US", "USD",
			"cor_1", "trace_1")
		if !errors.Is(err, order.ErrInvalidOrderType) {
			t.Fatalf("expected ErrInvalidOrderType, got %v", err)
		}
		if len(repo.orders) != 0 {
			t.Errorf("expected no order persisted on validation failure")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox message on validation failure")
		}
	})

	t.Run("repository failure propagates and skips outbox write", func(t *testing.T) {
		repo := newFakeOrderRepo()
		repo.createErr = errors.New("db unavailable")
		itemRepo := newFakeOrderItemRepo()
		outboxRepo := &fakeOutboxRepo{}
		ownership := validOwnership()
		uc := WithSellability(NewOrderUsecase(repo, itemRepo, outboxRepo, &fakeTxManager{}, ownership), allowSellable{})

		_, err := uc.CreateOrder(context.Background(),
			"ord_1", "tn_1", "brand_1", "cust_1", "acc_1", "sub_1",
			order.TypeNewService, "cat_v1", "pol_v1", "US", "US", "USD",
			"cor_1", "trace_1")
		if err == nil {
			t.Fatalf("expected error from repository failure")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox message when persistence fails")
		}
	})
}

func TestOrderUsecase_CreateOrderRejectsUnverifiedOwnership(t *testing.T) {
	tests := []struct {
		name string
		err  error
	}{
		{name: "customer belongs to another tenant", err: ErrCustomerAccountNotOwned},
		{name: "account belongs to another tenant", err: ErrCustomerAccountNotOwned},
		{name: "account belongs to a different customer", err: ErrCustomerAccountNotOwned},
		{name: "ownership lookup unavailable", err: ErrOwnershipLookupUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newFakeOrderRepo()
			outboxRepo := &fakeOutboxRepo{}
			validator := &fakeOwnershipValidator{err: tt.err}
			uc := WithSellability(NewOrderUsecase(repo, newFakeOrderItemRepo(), outboxRepo, &fakeTxManager{}, validator), allowSellable{})

			_, err := uc.CreateOrder(context.Background(), "ord_1", "tn_1", "brand_1", "cust_1", "acc_1", "sub_1",
				order.TypeNewService, "cat_v1", "pol_v1", "US", "US", "USD", "cor_1", "trace_1")
			if !errors.Is(err, tt.err) {
				t.Fatalf("got error %v, want %v", err, tt.err)
			}
			if len(repo.orders) != 0 || len(outboxRepo.messages) != 0 {
				t.Fatalf("rejected order wrote records/events: orders=%d outbox=%d", len(repo.orders), len(outboxRepo.messages))
			}
		})
	}

	t.Run("missing lookup fails closed", func(t *testing.T) {
		repo := newFakeOrderRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewOrderUsecase(repo, newFakeOrderItemRepo(), outboxRepo, &fakeTxManager{}), allowSellable{})
		_, err := uc.CreateOrder(context.Background(), "ord_1", "tn_1", "brand_1", "cust_1", "acc_1", "sub_1",
			order.TypeNewService, "cat_v1", "pol_v1", "US", "US", "USD", "cor_1", "trace_1")
		if !errors.Is(err, ErrOwnershipLookupUnavailable) {
			t.Fatalf("got error %v, want ErrOwnershipLookupUnavailable", err)
		}
		if len(repo.orders) != 0 || len(outboxRepo.messages) != 0 {
			t.Fatalf("missing ownership lookup wrote records/events: orders=%d outbox=%d", len(repo.orders), len(outboxRepo.messages))
		}
	})
}

func TestOrderUsecase_AddOrderItem(t *testing.T) {
	t.Run("adds an order item and writes outbox event", func(t *testing.T) {
		repo := newFakeOrderRepo()
		repo.orders["ord_1"] = &order.Order{OrderID: "ord_1", TenantID: "tn_1", Status: order.StatusPending}
		itemRepo := newFakeOrderItemRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewOrderUsecase(repo, itemRepo, outboxRepo, &fakeTxManager{}), allowSellable{})

		created, err := uc.AddOrderItem(context.Background(),
			"tn_1", "item_1", "ord_1", "prod_1", "offer_1", "cat_v1", "USD",
			"cor_1", "trace_1", 2, 5000)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if created.Quantity != 2 {
			t.Errorf("expected quantity 2, got %d", created.Quantity)
		}
		if created.TenantID != "tn_1" || itemRepo.items["item_1"].TenantID != "tn_1" {
			t.Errorf("expected the item to be persisted under the order's tenant tn_1, got %q", itemRepo.items["item_1"].TenantID)
		}
		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != orderitem.EventOrderItemCreated {
			t.Errorf("expected an ordering.order_item.created.v1 outbox event")
		}
	})

	t.Run("invalid quantity rejected before persistence", func(t *testing.T) {
		repo := newFakeOrderRepo()
		repo.orders["ord_1"] = &order.Order{OrderID: "ord_1", TenantID: "tn_1", Status: order.StatusPending}
		itemRepo := newFakeOrderItemRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewOrderUsecase(repo, itemRepo, outboxRepo, &fakeTxManager{}), allowSellable{})

		_, err := uc.AddOrderItem(context.Background(),
			"tn_1", "item_1", "ord_1", "prod_1", "offer_1", "cat_v1", "USD",
			"cor_1", "trace_1", 0, 5000)
		if err == nil {
			t.Fatalf("expected validation error")
		}
		if len(itemRepo.items) != 0 {
			t.Errorf("expected no item persisted on validation failure")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox message on validation failure")
		}
	})
}

func TestOrderUsecase_ValidateOrder(t *testing.T) {
	t.Run("moves a pending order to validating", func(t *testing.T) {
		repo := newFakeOrderRepo()
		repo.orders["ord_1"] = &order.Order{OrderID: "ord_1", TenantID: "tn_1", Status: order.StatusPending, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewOrderUsecase(repo, newFakeOrderItemRepo(), outboxRepo, &fakeTxManager{}), allowSellable{})

		err := uc.ValidateOrder(context.Background(), "tn_1", "ord_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "ord_1")
		if stored.Status != order.StatusValidating {
			t.Errorf("expected status %s, got %s", order.StatusValidating, stored.Status)
		}
		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "ordering.order.validation_started.v1" {
			t.Errorf("expected ordering.order.validation_started.v1 outbox event")
		}
	})

	t.Run("errors when order does not exist", func(t *testing.T) {
		repo := newFakeOrderRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewOrderUsecase(repo, newFakeOrderItemRepo(), outboxRepo, &fakeTxManager{}), allowSellable{})

		err := uc.ValidateOrder(context.Background(), "tn_1", "does_not_exist")
		if err == nil {
			t.Fatalf("expected error for missing order")
		}
	})

	t.Run("illegal state transition is rejected and not persisted", func(t *testing.T) {
		repo := newFakeOrderRepo()
		repo.orders["ord_1"] = &order.Order{OrderID: "ord_1", TenantID: "tn_1", Status: order.StatusCompleted, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewOrderUsecase(repo, newFakeOrderItemRepo(), outboxRepo, &fakeTxManager{}), allowSellable{})

		err := uc.ValidateOrder(context.Background(), "tn_1", "ord_1")
		if !errors.Is(err, order.ErrInvalidLifecycleTransition) {
			t.Fatalf("expected ErrInvalidLifecycleTransition, got %v", err)
		}
		if repo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox event on illegal transition")
		}
	})
}

func TestOrderUsecase_ConfirmOrder(t *testing.T) {
	t.Run("confirms a validating order", func(t *testing.T) {
		repo := newFakeOrderRepo()
		repo.orders["ord_1"] = &order.Order{OrderID: "ord_1", TenantID: "tn_1", Status: order.StatusValidating, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewOrderUsecase(repo, newFakeOrderItemRepo(), outboxRepo, &fakeTxManager{}), allowSellable{})

		err := uc.ConfirmOrder(context.Background(), "tn_1", "ord_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "ord_1")
		if stored.Status != order.StatusConfirmed {
			t.Errorf("expected status %s, got %s", order.StatusConfirmed, stored.Status)
		}
	})

	t.Run("illegal state transition is rejected and not persisted", func(t *testing.T) {
		repo := newFakeOrderRepo()
		repo.orders["ord_1"] = &order.Order{OrderID: "ord_1", TenantID: "tn_1", Status: order.StatusPending, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewOrderUsecase(repo, newFakeOrderItemRepo(), outboxRepo, &fakeTxManager{}), allowSellable{})

		err := uc.ConfirmOrder(context.Background(), "tn_1", "ord_1")
		if !errors.Is(err, order.ErrInvalidLifecycleTransition) {
			t.Fatalf("expected ErrInvalidLifecycleTransition, got %v", err)
		}
		if repo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox event on illegal transition")
		}
	})
}

func TestOrderUsecase_StartProvisioning(t *testing.T) {
	t.Run("starts provisioning for a confirmed order", func(t *testing.T) {
		repo := newFakeOrderRepo()
		repo.orders["ord_1"] = &order.Order{OrderID: "ord_1", TenantID: "tn_1", Status: order.StatusConfirmed, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewOrderUsecase(repo, newFakeOrderItemRepo(), outboxRepo, &fakeTxManager{}), allowSellable{})

		err := uc.StartProvisioning(context.Background(), "tn_1", "ord_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "ord_1")
		if stored.Status != order.StatusProvisioning {
			t.Errorf("expected status %s, got %s", order.StatusProvisioning, stored.Status)
		}
	})

	t.Run("illegal state transition is rejected and not persisted", func(t *testing.T) {
		repo := newFakeOrderRepo()
		repo.orders["ord_1"] = &order.Order{OrderID: "ord_1", TenantID: "tn_1", Status: order.StatusPending, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewOrderUsecase(repo, newFakeOrderItemRepo(), outboxRepo, &fakeTxManager{}), allowSellable{})

		err := uc.StartProvisioning(context.Background(), "tn_1", "ord_1")
		if !errors.Is(err, order.ErrInvalidLifecycleTransition) {
			t.Fatalf("expected ErrInvalidLifecycleTransition, got %v", err)
		}
		if repo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
	})

	t.Run("repository update failure propagates without outbox write", func(t *testing.T) {
		repo := newFakeOrderRepo()
		repo.orders["ord_1"] = &order.Order{OrderID: "ord_1", TenantID: "tn_1", Status: order.StatusConfirmed, Version: 1}
		repo.updateErr = errors.New("db unavailable")
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewOrderUsecase(repo, newFakeOrderItemRepo(), outboxRepo, &fakeTxManager{}), allowSellable{})

		err := uc.StartProvisioning(context.Background(), "tn_1", "ord_1")
		if err == nil {
			t.Fatalf("expected error from repository failure")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox message when persistence fails")
		}
	})
}

func TestOrderUsecase_ActivateOrder(t *testing.T) {
	t.Run("activates a provisioning order", func(t *testing.T) {
		repo := newFakeOrderRepo()
		repo.orders["ord_1"] = &order.Order{OrderID: "ord_1", TenantID: "tn_1", Status: order.StatusProvisioning, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewOrderUsecase(repo, newFakeOrderItemRepo(), outboxRepo, &fakeTxManager{}), allowSellable{})

		err := uc.ActivateOrder(context.Background(), "tn_1", "ord_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "ord_1")
		if stored.Status != order.StatusActive {
			t.Errorf("expected status %s, got %s", order.StatusActive, stored.Status)
		}
	})

	t.Run("illegal state transition is rejected", func(t *testing.T) {
		repo := newFakeOrderRepo()
		repo.orders["ord_1"] = &order.Order{OrderID: "ord_1", TenantID: "tn_1", Status: order.StatusPending, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewOrderUsecase(repo, newFakeOrderItemRepo(), outboxRepo, &fakeTxManager{}), allowSellable{})

		err := uc.ActivateOrder(context.Background(), "tn_1", "ord_1")
		if !errors.Is(err, order.ErrInvalidLifecycleTransition) {
			t.Fatalf("expected ErrInvalidLifecycleTransition, got %v", err)
		}
		if repo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
	})
}

func TestOrderUsecase_CompleteOrder(t *testing.T) {
	t.Run("completes an active order", func(t *testing.T) {
		repo := newFakeOrderRepo()
		repo.orders["ord_1"] = &order.Order{OrderID: "ord_1", TenantID: "tn_1", Status: order.StatusActive, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewOrderUsecase(repo, newFakeOrderItemRepo(), outboxRepo, &fakeTxManager{}), allowSellable{})

		err := uc.CompleteOrder(context.Background(), "tn_1", "ord_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "ord_1")
		if stored.Status != order.StatusCompleted {
			t.Errorf("expected status %s, got %s", order.StatusCompleted, stored.Status)
		}
	})

	t.Run("illegal state transition is rejected", func(t *testing.T) {
		repo := newFakeOrderRepo()
		repo.orders["ord_1"] = &order.Order{OrderID: "ord_1", TenantID: "tn_1", Status: order.StatusProvisioning, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewOrderUsecase(repo, newFakeOrderItemRepo(), outboxRepo, &fakeTxManager{}), allowSellable{})

		err := uc.CompleteOrder(context.Background(), "tn_1", "ord_1")
		if !errors.Is(err, order.ErrInvalidLifecycleTransition) {
			t.Fatalf("expected ErrInvalidLifecycleTransition, got %v", err)
		}
	})
}

// TestOrderUsecase_SagaCompensation_FailOrder verifies the saga-compensation path
// (Fail is the compensating action for a failed downstream step). A failure applied
// to an order already in a terminal state must not mutate stored state or emit a
// stray compensation event on top of it.
func TestOrderUsecase_FailOrder(t *testing.T) {
	t.Run("fails a provisioning order as saga compensation", func(t *testing.T) {
		repo := newFakeOrderRepo()
		repo.orders["ord_1"] = &order.Order{OrderID: "ord_1", TenantID: "tn_1", Status: order.StatusProvisioning, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewOrderUsecase(repo, newFakeOrderItemRepo(), outboxRepo, &fakeTxManager{}), allowSellable{})

		err := uc.FailOrder(context.Background(), "tn_1", "ord_1", "provisioning provider timeout")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "ord_1")
		if stored.Status != order.StatusFailed {
			t.Errorf("expected status %s, got %s", order.StatusFailed, stored.Status)
		}
		if stored.FailureReason != "provisioning provider timeout" {
			t.Errorf("expected failure reason to be recorded, got %q", stored.FailureReason)
		}
		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "ordering.order.failed.v1" {
			t.Errorf("expected ordering.order.failed.v1 compensation outbox event")
		}
	})

	t.Run("cannot fail an already-completed order (no double compensation)", func(t *testing.T) {
		repo := newFakeOrderRepo()
		repo.orders["ord_1"] = &order.Order{OrderID: "ord_1", TenantID: "tn_1", Status: order.StatusCompleted, Version: 3}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewOrderUsecase(repo, newFakeOrderItemRepo(), outboxRepo, &fakeTxManager{}), allowSellable{})

		err := uc.FailOrder(context.Background(), "tn_1", "ord_1", "late failure")
		if !errors.Is(err, order.ErrInvalidLifecycleTransition) {
			t.Fatalf("expected ErrInvalidLifecycleTransition, got %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "ord_1")
		if stored.Status != order.StatusCompleted {
			t.Errorf("expected order to remain COMPLETED, got %s", stored.Status)
		}
		if repo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal compensation attempt")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox event on illegal compensation attempt")
		}
	})
}

func TestOrderUsecase_CancelOrder(t *testing.T) {
	t.Run("cancels a pending order", func(t *testing.T) {
		repo := newFakeOrderRepo()
		repo.orders["ord_1"] = &order.Order{OrderID: "ord_1", TenantID: "tn_1", Status: order.StatusPending, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewOrderUsecase(repo, newFakeOrderItemRepo(), outboxRepo, &fakeTxManager{}), allowSellable{})

		err := uc.CancelOrder(context.Background(), "tn_1", "ord_1", "customer request")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "ord_1")
		if stored.Status != order.StatusCancelled {
			t.Errorf("expected status %s, got %s", order.StatusCancelled, stored.Status)
		}
	})

	t.Run("cannot cancel an already cancelled order", func(t *testing.T) {
		repo := newFakeOrderRepo()
		repo.orders["ord_1"] = &order.Order{OrderID: "ord_1", TenantID: "tn_1", Status: order.StatusCancelled, Version: 2}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewOrderUsecase(repo, newFakeOrderItemRepo(), outboxRepo, &fakeTxManager{}), allowSellable{})

		err := uc.CancelOrder(context.Background(), "tn_1", "ord_1", "customer request")
		if !errors.Is(err, order.ErrInvalidLifecycleTransition) {
			t.Fatalf("expected ErrInvalidLifecycleTransition, got %v", err)
		}
		if repo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox event on illegal transition")
		}
	})

	t.Run("errors when order does not exist", func(t *testing.T) {
		repo := newFakeOrderRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewOrderUsecase(repo, newFakeOrderItemRepo(), outboxRepo, &fakeTxManager{}), allowSellable{})

		err := uc.CancelOrder(context.Background(), "tn_1", "does_not_exist", "reason")
		if err == nil {
			t.Fatalf("expected error for missing order")
		}
	})
}

func TestOrderUsecase_GetOrder(t *testing.T) {
	t.Run("returns persisted order", func(t *testing.T) {
		repo := newFakeOrderRepo()
		repo.orders["ord_1"] = &order.Order{OrderID: "ord_1", TenantID: "tn_1", Status: order.StatusPending}
		uc := WithSellability(NewOrderUsecase(repo, newFakeOrderItemRepo(), &fakeOutboxRepo{}, &fakeTxManager{}), allowSellable{})

		got, err := uc.GetOrder(context.Background(), "tn_1", "ord_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.OrderID != "ord_1" {
			t.Errorf("expected ord_1, got %s", got.OrderID)
		}
	})

	t.Run("repository failure propagates", func(t *testing.T) {
		repo := newFakeOrderRepo()
		repo.getErr = errors.New("db unavailable")
		uc := WithSellability(NewOrderUsecase(repo, newFakeOrderItemRepo(), &fakeOutboxRepo{}, &fakeTxManager{}), allowSellable{})

		_, err := uc.GetOrder(context.Background(), "tn_1", "ord_1")
		if err == nil {
			t.Fatalf("expected error from repository failure")
		}
	})
}

func TestOrderUsecase_ListOrdersByAccount(t *testing.T) {
	repo := newFakeOrderRepo()
	repo.orders["ord_1"] = &order.Order{OrderID: "ord_1", TenantID: "tn_1", AccountID: "acc_1"}
	repo.orders["ord_2"] = &order.Order{OrderID: "ord_2", TenantID: "tn_1", AccountID: "acc_2"}
	uc := WithSellability(NewOrderUsecase(repo, newFakeOrderItemRepo(), &fakeOutboxRepo{}, &fakeTxManager{}), allowSellable{})

	got, err := uc.ListOrdersByAccount(context.Background(), "tn_1", "acc_1", 10, 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 order, got %d", len(got))
	}
}

func TestOrderUsecase_ListOrdersByCustomer(t *testing.T) {
	repo := newFakeOrderRepo()
	repo.orders["ord_1"] = &order.Order{OrderID: "ord_1", TenantID: "tn_1", CustomerID: "cust_1"}
	repo.orders["ord_2"] = &order.Order{OrderID: "ord_2", TenantID: "tn_1", CustomerID: "cust_2"}
	uc := WithSellability(NewOrderUsecase(repo, newFakeOrderItemRepo(), &fakeOutboxRepo{}, &fakeTxManager{}), allowSellable{})

	got, err := uc.ListOrdersByCustomer(context.Background(), "tn_1", "cust_1", 10, 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 order, got %d", len(got))
	}
}

func TestOrderUsecase_ListOrdersByTenant(t *testing.T) {
	repo := newFakeOrderRepo()
	repo.orders["ord_1"] = &order.Order{OrderID: "ord_1", TenantID: "tn_1", CustomerID: "cust_1"}
	repo.orders["ord_2"] = &order.Order{OrderID: "ord_2", TenantID: "tn_1", CustomerID: "cust_2"}
	repo.orders["ord_3"] = &order.Order{OrderID: "ord_3", TenantID: "tn_2", CustomerID: "cust_3"}
	uc := WithSellability(NewOrderUsecase(repo, newFakeOrderItemRepo(), &fakeOutboxRepo{}, &fakeTxManager{}), allowSellable{})

	got, err := uc.ListOrdersByTenant(context.Background(), "tn_1", "", 10, 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 orders for tn_1 regardless of customer/account, got %d", len(got))
	}
}

func TestOrderUsecase_ListOrdersByTenant_FilteredByBrand(t *testing.T) {
	repo := newFakeOrderRepo()
	repo.orders["ord_1"] = &order.Order{OrderID: "ord_1", TenantID: "tn_1", BrandID: "brand_vodafone", CustomerID: "cust_1"}
	repo.orders["ord_2"] = &order.Order{OrderID: "ord_2", TenantID: "tn_1", BrandID: "brand_idea", CustomerID: "cust_2"}
	uc := WithSellability(NewOrderUsecase(repo, newFakeOrderItemRepo(), &fakeOutboxRepo{}, &fakeTxManager{}), allowSellable{})

	got, err := uc.ListOrdersByTenant(context.Background(), "tn_1", "brand_vodafone", 10, 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 1 || got[0].OrderID != "ord_1" {
		t.Fatalf("expected only ord_1 (brand_vodafone), got %v", got)
	}
}

func TestOrderUsecase_ListOrderItems(t *testing.T) {
	repo := newFakeOrderRepo()
	repo.orders["ord_1"] = &order.Order{OrderID: "ord_1", TenantID: "tn_1"}
	itemRepo := newFakeOrderItemRepo()
	itemRepo.items["item_1"] = &orderitem.OrderItem{OrderItemID: "item_1", OrderID: "ord_1", TenantID: "tn_1"}
	uc := WithSellability(NewOrderUsecase(repo, itemRepo, &fakeOutboxRepo{}, &fakeTxManager{}), allowSellable{})

	got, err := uc.ListOrderItems(context.Background(), "tn_1", "ord_1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 item, got %d", len(got))
	}
}
