package provisioning

import "context"

type ProvisioningRepository interface {
	Create(ctx context.Context, p *ProvisioningRecord) error
	GetByID(ctx context.Context, tenantID, provisioningID string) (*ProvisioningRecord, error)
	GetByOrderID(ctx context.Context, tenantID, orderID string) (*ProvisioningRecord, error)
	Update(ctx context.Context, p *ProvisioningRecord) error
	ListByCustomer(ctx context.Context, tenantID, customerID string, limit, offset int) ([]*ProvisioningRecord, error)
}
