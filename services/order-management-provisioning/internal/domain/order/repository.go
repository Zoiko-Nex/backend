package order

import "context"

type OrderRepository interface {
	Create(ctx context.Context, o *Order) error
	GetByID(ctx context.Context, tenantID, orderID string) (*Order, error)
	// GetByIDForUpdate is GetByID holding a row lock until the surrounding
	// transaction ends. Callers that must serialise against other writers of
	// the same order (manual fulfilment) use it inside a transaction.
	GetByIDForUpdate(ctx context.Context, tenantID, orderID string) (*Order, error)
	// Update persists exactly one state transition. It fails with
	// ErrVersionConflict, writing nothing, if the order changed since it was
	// loaded (optimistic lock on version).
	Update(ctx context.Context, o *Order) error
	ListByAccount(ctx context.Context, tenantID, accountID string, limit, offset int) ([]*Order, error)
	ListByCustomer(ctx context.Context, tenantID, customerID string, limit, offset int) ([]*Order, error)
	// ListByTenant returns every order for a tenant regardless of account or
	// customer, most recent first - used by the platform-admin cross-tenant
	// activity view (see internal/delivery/http/handlers.go ListOrdersForTenant).
	// brandID is an optional filter; empty means every brand under the tenant.
	ListByTenant(ctx context.Context, tenantID, brandID string, limit, offset int) ([]*Order, error)
}
