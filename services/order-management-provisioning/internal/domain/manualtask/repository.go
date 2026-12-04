package manualtask

import "context"

// Filter narrows a queue listing. TenantID is mandatory; BrandID, when set,
// restricts the listing to that brand (brand isolation for brand-scoped
// operators). Status and SupplierCode are optional.
type Filter struct {
	TenantID     string
	BrandID      string
	Status       string
	SupplierCode string
	Limit        int
	Offset       int
}

// Repository persists tasks and their audit trail. Every method is
// tenant-scoped; a task of another tenant is indistinguishable from a missing
// one (nil, nil).
type Repository interface {
	Create(ctx context.Context, t *Task) error
	GetByID(ctx context.Context, tenantID, taskID string) (*Task, error)
	// GetByIDForUpdate locks the task row until the transaction ends.
	GetByIDForUpdate(ctx context.Context, tenantID, taskID string) (*Task, error)
	// ListOpenByOrderForUpdate locks and returns the order's OPEN/CLAIMED tasks.
	ListOpenByOrderForUpdate(ctx context.Context, tenantID, orderID string) ([]*Task, error)
	// ListOpenByProvisioningForUpdate locks and returns the provisioning
	// record's OPEN/CLAIMED tasks (at most one, by uq_manual_task_open_per_provisioning).
	ListOpenByProvisioningForUpdate(ctx context.Context, tenantID, provisioningID string) ([]*Task, error)
	ListByOrder(ctx context.Context, tenantID, orderID string) ([]*Task, error)
	List(ctx context.Context, f Filter) ([]*Task, error)
	// Update persists exactly one transition (optimistic lock on version);
	// ErrVersionConflict if the task changed since it was loaded.
	Update(ctx context.Context, t *Task) error
	AppendAction(ctx context.Context, a *Action) error
	ListActions(ctx context.Context, tenantID, taskID string) ([]*Action, error)
}
