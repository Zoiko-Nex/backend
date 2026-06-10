package lifecycle

import "context"

type LifecycleRepository interface {
	Create(ctx context.Context, e *LifecycleEvent) error
	ListByCustomerID(ctx context.Context, tenantID, customerID string, limit, offset int) ([]*LifecycleEvent, error)
	GetByID(ctx context.Context, tenantID, eventID string) (*LifecycleEvent, error)
}
