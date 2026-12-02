package orderitem

import "context"

// OrderItemRepository persists order items. Every method is tenant-scoped on the
// item's own tenant_id, independently of any parent-order check the caller made:
// an empty tenant is refused with ErrMissingTenantID, and a row belonging to
// another tenant is never returned.
type OrderItemRepository interface {
	// Create persists i. i.TenantID is required.
	Create(ctx context.Context, i *OrderItem) error
	ListByOrder(ctx context.Context, tenantID, orderID string) ([]*OrderItem, error)
	GetByID(ctx context.Context, tenantID, orderItemID string) (*OrderItem, error)
}
