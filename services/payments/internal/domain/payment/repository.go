package payment

import "context"

// Repository persists payment intents and their append-only event log.
//
// A payment intent is Class A once CAPTURED: Update is permitted only for the
// governed forward transitions enforced by the aggregate, guarded by optimistic
// locking on `version`. There is intentionally no Delete.
type Repository interface {
	Create(ctx context.Context, pi *PaymentIntent) error
	// Update persists a state transition using optimistic locking on version.
	Update(ctx context.Context, pi *PaymentIntent) error
	GetByID(ctx context.Context, tenantID, id string) (*PaymentIntent, error)
	// GetByIDForUpdate reads the intent and locks its row until the surrounding
	// transaction ends, so concurrent refunds against one payment are decided
	// one at a time. Must run inside a transaction.
	GetByIDForUpdate(ctx context.Context, tenantID, id string) (*PaymentIntent, error)
	// FindByIdempotencyKey returns an existing intent for replay-safe creation.
	FindByIdempotencyKey(ctx context.Context, tenantID, idempotencyKey string) (*PaymentIntent, error)
	// FindByProviderPaymentID resolves the intent a webhook refers to.
	FindByProviderPaymentID(ctx context.Context, tenantID, providerName, providerPaymentID string) (*PaymentIntent, error)
	ListByAccount(ctx context.Context, tenantID, accountID, status string, limit int, cursor string) ([]PaymentIntent, string, error)
	ListByTenant(ctx context.Context, tenantID, status string, limit int, cursor string) ([]PaymentIntent, string, error)

	// AppendEvent writes one immutable row to the payment_events log.
	AppendEvent(ctx context.Context, ev *PaymentEvent) error
	ListEvents(ctx context.Context, tenantID, paymentIntentID string) ([]PaymentEvent, error)
	// ProviderEventSeen reports whether a provider_event_id was already recorded
	// — the idempotency guard for inbound webhook reconciliation.
	ProviderEventSeen(ctx context.Context, tenantID, providerEventID string) (bool, error)

	// Dashboard counters. CountByStatus counts real payments only; payments the
	// removed simulated gateway handled (no money moved) are counted apart by
	// CountSimulated so they never inflate the totals (frontend #136).
	CountByStatus(ctx context.Context, tenantID string) (map[string]int, error)
	CountSimulated(ctx context.Context, tenantID string) (int, error)
}
