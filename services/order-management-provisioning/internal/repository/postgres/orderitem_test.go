package postgres

import (
	"context"
	"errors"
	"testing"

	"zoikonex/order-management-provisioning/internal/domain/orderitem"
)

// The repository refuses a tenantless read or write before it touches the
// database. The repository is built with a nil pool: reaching a query would
// panic, so a pass also proves no SQL was attempted. The tenant predicates in the
// SQL itself need a database and are not exercised here.
func TestOrderItemRepositoryRefusesAnEmptyTenant(t *testing.T) {
	repo := NewOrderItemRepository(nil)
	ctx := context.Background()

	if err := repo.Create(ctx, &orderitem.OrderItem{OrderID: "o", ProductID: "p", Quantity: 1}); !errors.Is(err, orderitem.ErrMissingTenantID) {
		t.Errorf("Create: expected ErrMissingTenantID, got %v", err)
	}
	if _, err := repo.ListByOrder(ctx, "", "o"); !errors.Is(err, orderitem.ErrMissingTenantID) {
		t.Errorf("ListByOrder: expected ErrMissingTenantID, got %v", err)
	}
	if _, err := repo.GetByID(ctx, "", "i"); !errors.Is(err, orderitem.ErrMissingTenantID) {
		t.Errorf("GetByID: expected ErrMissingTenantID, got %v", err)
	}
}
