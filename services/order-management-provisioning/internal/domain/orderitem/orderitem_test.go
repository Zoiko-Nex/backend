package orderitem

import (
	"errors"
	"testing"
)

func TestOrderItem_Create(t *testing.T) {
	t.Run("creates a valid order item in PENDING status", func(t *testing.T) {
		i := &OrderItem{}
		event, err := i.Create("item_1", "ord_1", "prod_1", "offer_1", "cat_v1",
			"USD", "cor_1", "trace_1", 2, 5000)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if i.Status != "PENDING" {
			t.Errorf("expected status PENDING, got %s", i.Status)
		}
		if i.Quantity != 2 {
			t.Errorf("expected quantity 2, got %d", i.Quantity)
		}
		if i.AmountMinorUnits != 5000 {
			t.Errorf("expected amount 5000, got %d", i.AmountMinorUnits)
		}
		if event.EventType != EventOrderItemCreated {
			t.Errorf("unexpected event type %s", event.EventType)
		}
	})

	t.Run("rejects missing order ID", func(t *testing.T) {
		i := &OrderItem{}
		_, err := i.Create("item_1", "", "prod_1", "offer_1", "cat_v1",
			"USD", "cor_1", "trace_1", 2, 5000)
		if !errors.Is(err, ErrMissingOrderID) {
			t.Fatalf("expected ErrMissingOrderID, got %v", err)
		}
	})

	t.Run("rejects missing product ID", func(t *testing.T) {
		i := &OrderItem{}
		_, err := i.Create("item_1", "ord_1", "", "offer_1", "cat_v1",
			"USD", "cor_1", "trace_1", 2, 5000)
		if !errors.Is(err, ErrMissingProductID) {
			t.Fatalf("expected ErrMissingProductID, got %v", err)
		}
	})

	t.Run("rejects quantity less than 1", func(t *testing.T) {
		i := &OrderItem{}
		_, err := i.Create("item_1", "ord_1", "prod_1", "offer_1", "cat_v1",
			"USD", "cor_1", "trace_1", 0, 5000)
		if !errors.Is(err, ErrInvalidQuantity) {
			t.Fatalf("expected ErrInvalidQuantity, got %v", err)
		}
	})

	t.Run("rejects negative quantity", func(t *testing.T) {
		i := &OrderItem{}
		_, err := i.Create("item_1", "ord_1", "prod_1", "offer_1", "cat_v1",
			"USD", "cor_1", "trace_1", -1, 5000)
		if !errors.Is(err, ErrInvalidQuantity) {
			t.Fatalf("expected ErrInvalidQuantity, got %v", err)
		}
	})
}
