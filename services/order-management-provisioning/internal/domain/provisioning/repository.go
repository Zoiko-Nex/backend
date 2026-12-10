package provisioning

import "context"

type ProvisioningRepository interface {
	Create(ctx context.Context, p *ProvisioningRecord) error
	GetByID(ctx context.Context, tenantID, provisioningID string) (*ProvisioningRecord, error)
	// GetByIDForUpdate is GetByID holding a row lock until the surrounding
	// transaction ends.
	GetByIDForUpdate(ctx context.Context, tenantID, provisioningID string) (*ProvisioningRecord, error)
	GetByOrderID(ctx context.Context, tenantID, orderID string) (*ProvisioningRecord, error)
	// Update persists exactly one state transition. It fails with
	// ErrVersionConflict, writing nothing, if the record changed since it was
	// loaded (optimistic lock on version).
	Update(ctx context.Context, p *ProvisioningRecord) error
	ListByCustomer(ctx context.Context, tenantID, customerID string, limit, offset int) ([]*ProvisioningRecord, error)
}

// OrderRecordLister lists every provisioning record of an order, including
// FAILED ones, for the order activation check (issue #70). Tenant-scoped: a
// record of another tenant is never returned.
type OrderRecordLister interface {
	ListByOrder(ctx context.Context, tenantID, orderID string) ([]*ProvisioningRecord, error)
}
