package offer

import "context"

type OfferRepository interface {
	Create(ctx context.Context, o *Offer) error
	GetByID(ctx context.Context, tenantID, offerID string) (*Offer, error)
	Update(ctx context.Context, o *Offer) error
	ListByProduct(ctx context.Context, tenantID, productID string, limit, offset int) ([]*Offer, error)
}
