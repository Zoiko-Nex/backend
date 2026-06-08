package address

import "context"

type AddressRepository interface {
	Create(ctx context.Context, a *Address) error
	GetByParty(ctx context.Context, partyID string) ([]Address, error)
	Update(ctx context.Context, a *Address) error
}
