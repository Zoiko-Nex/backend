package order

import "context"

type OrderRepository interface {
	Create(ctx context.Context, o *Order) error
	GetByID(ctx context.Context, tenantID, orderID string) (*Order, error)
	Update(ctx context.Context, o *Order) error
	ListByAccount(ctx context.Context, tenantID, accountID string, limit, offset int) ([]*Order, error)
	ListByCustomer(ctx context.Context, tenantID, customerID string, limit, offset int) ([]*Order, error)
	// ListByTenant returns every order for a tenant regardless of account or
	// customer, most recent first - used by the platform-admin cross-tenant
	// activity view (see internal/delivery/http/handlers.go ListOrdersForTenant).
	// brandID is an optional filter; empty means every brand under the tenant.
	ListByTenant(ctx context.Context, tenantID, brandID string, limit, offset int) ([]*Order, error)
}
