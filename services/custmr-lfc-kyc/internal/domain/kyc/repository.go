package kyc

import "context"

type KYCRepository interface {
	Create(ctx context.Context, c *KYCCase) error
	GetByID(ctx context.Context, tenantID, caseID string) (*KYCCase, error)
	GetByCustomerID(ctx context.Context, tenantID, customerID string) (*KYCCase, error)
	Update(ctx context.Context, c *KYCCase) error
	List(ctx context.Context, tenantID string, limit, offset int) ([]*KYCCase, error)
}
