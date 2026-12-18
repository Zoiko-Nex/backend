package refund

import "context"

// Repository persists refunds (Class A). Refunds are append-and-progress only;
// state advances through the aggregate's transitions under optimistic locking.
type Repository interface {
	Create(ctx context.Context, r *Refund) error
	Update(ctx context.Context, r *Refund) error
	GetByID(ctx context.Context, tenantID, id string) (*Refund, error)
	// GetByIDForUpdate reads the refund and locks its row until the surrounding
	// transaction ends. Must run inside a transaction.
	GetByIDForUpdate(ctx context.Context, tenantID, id string) (*Refund, error)
	FindByIdempotencyKey(ctx context.Context, tenantID, idempotencyKey string) (*Refund, error)
	ListByIntent(ctx context.Context, tenantID, paymentIntentID string) ([]Refund, error)
	// SumRefundedMinor returns the total of non-FAILED refund amounts for an
	// intent — used to decide whether a refund fully reverses the capture.
	SumRefundedMinor(ctx context.Context, tenantID, paymentIntentID string) (int64, error)
	// SumSettledMinor returns the total of refunds the provider has accepted
	// (PROCESSING or COMPLETED) for an intent. Reservations still PENDING are
	// not counted: their provider outcome is not yet recorded.
	SumSettledMinor(ctx context.Context, tenantID, paymentIntentID string) (int64, error)
	// TryLockDispatch claims the right to call the provider for one refund, so
	// at most one request across all replicas sends it at a time. ok is false
	// when another holder has it. unlock must be called once the provider
	// answer is recorded; it never fails the caller.
	TryLockDispatch(ctx context.Context, tenantID, refundID string) (unlock func(), ok bool, err error)
}
