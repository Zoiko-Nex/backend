package refund

import "context"

// Repository persists refunds (Class A). Refunds are append-and-progress only;
// state advances through the aggregate's transitions under optimistic locking.
type Repository interface {
	Create(ctx context.Context, r *Refund) error
	Update(ctx context.Context, r *Refund) error
	GetByID(ctx context.Context, tenantID, id string) (*Refund, error)
	FindByIdempotencyKey(ctx context.Context, tenantID, idempotencyKey string) (*Refund, error)
	ListByIntent(ctx context.Context, tenantID, paymentIntentID string) ([]Refund, error)
	// SumRefundedMinor returns the total of non-FAILED refund amounts for an
	// intent — used to decide whether a refund fully reverses the capture.
	SumRefundedMinor(ctx context.Context, tenantID, paymentIntentID string) (int64, error)
}
