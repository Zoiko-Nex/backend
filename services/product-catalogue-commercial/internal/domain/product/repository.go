package product

import "context"

type ProductRepository interface {
	Create(ctx context.Context, p *Product) error
	GetByID(ctx context.Context, tenantID, productID string) (*Product, error)
	Update(ctx context.Context, p *Product) error
	List(ctx context.Context, tenantID, brandID, status string, limit, offset int) ([]*Product, error)
}
