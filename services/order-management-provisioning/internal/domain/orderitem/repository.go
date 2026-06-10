package orderitem

import "context"

type OrderItemRepository interface {
	Create(ctx context.Context, i *OrderItem) error
	ListByOrder(ctx context.Context, orderID string) ([]*OrderItem, error)
	GetByID(ctx context.Context, orderItemID string) (*OrderItem, error)
}
