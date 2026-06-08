package account

import "context"

type AccountRepository interface {
	Create(ctx context.Context, a *Account) error
	GetByID(ctx context.Context, tenantID, accountID string) (*Account, error)
	Update(ctx context.Context, a *Account) error
	ListByCustomer(ctx context.Context, tenantID, customerID string) ([]Account, error)
}
