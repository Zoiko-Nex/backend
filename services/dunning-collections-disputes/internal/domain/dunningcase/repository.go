package dunningcase

import "context"

type Repository interface {
	Create(ctx context.Context, dc *DunningCase) error
	GetByID(ctx context.Context, tenantID, id string) (*DunningCase, error)
	Update(ctx context.Context, dc *DunningCase) error
	List(ctx context.Context, tenantID, status, invoiceID string, limit, offset int) ([]DunningCase, error)
}
