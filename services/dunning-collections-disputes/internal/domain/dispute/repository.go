package dispute

import "context"

type Repository interface {
	Create(ctx context.Context, d *Dispute) error
	GetByID(ctx context.Context, tenantID, id string) (*Dispute, error)
	Update(ctx context.Context, d *Dispute) error
	List(ctx context.Context, tenantID, status, invoiceID string, limit, offset int) ([]Dispute, error)
}
