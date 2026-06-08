package party

import "context"

type PartyRepository interface {
	Create(ctx context.Context, p *Party) error
	GetByID(ctx context.Context, tenantID, partyID string) (*Party, error)
	Update(ctx context.Context, p *Party) error
}
