package order

import "context"

type OrderRepository interface {
	Create(ctx context.Context, o *Order) error
	GetByID(ctx context.Context, tenantID, orderID string) (*Order, error)
	Update(ctx context.Context, o *Order) error
	ListByAccount(ctx context.Context, tenantID, accountID string, limit, offset int) ([]*Order, error)
	ListByCustomer(ctx context.Context, tenantID, customerID string, limit, offset int) ([]*Order, error)
}
