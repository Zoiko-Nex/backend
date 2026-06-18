package settlement

import "context"

// Repository persists immutable settlement records. No Update / Delete.
type Repository interface {
	Create(ctx context.Context, s *Settlement) error
	GetByID(ctx context.Context, tenantID, id string) (*Settlement, error)
	ListByIntent(ctx context.Context, tenantID, paymentIntentID string) ([]Settlement, error)
}
