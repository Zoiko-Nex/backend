package customer

import "context"

type CustomerRepository interface {
	Create(ctx context.Context, c *Customer) error
	GetByID(ctx context.Context, tenantID, customerID string) (*Customer, error)
	Update(ctx context.Context, c *Customer) error
	List(ctx context.Context, tenantID string) ([]Customer, error)
}
