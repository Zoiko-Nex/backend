package contact

import "context"

type ContactRepository interface {
	Create(ctx context.Context, c *ContactMethod) error
	GetByParty(ctx context.Context, partyID string) ([]ContactMethod, error)
	Update(ctx context.Context, c *ContactMethod) error
}
