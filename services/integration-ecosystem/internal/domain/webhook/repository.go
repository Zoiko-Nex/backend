package webhook

import (
	"context"
	"time"
)

// SubscriptionRepository persists tenant listener registrations.
//
// Reads are tenant-scoped from the request context, with one deliberate
// exception: ListActiveForEvent and the dispatcher's lookups run on behalf of the
// platform (a background worker has no tenant context), so they are explicit
// about crossing tenants and are never reachable from a tenant-facing route.
type SubscriptionRepository interface {
	Create(ctx context.Context, s *Subscription) error
	GetByID(ctx context.Context, id string) (*Subscription, error)
	ListByTenant(ctx context.Context, status string) ([]Subscription, error)
	Update(ctx context.Context, s *Subscription) error
	Delete(ctx context.Context, id string) error

	// ListActiveForEvent returns every ACTIVE subscription in the given tenant
	// whose filter matches the event type. Tenant is passed explicitly because
	// fan-out is driven by the event, not by an inbound request.
	ListActiveForEvent(ctx context.Context, tenantID, eventType string) ([]Subscription, error)

	// GetForDispatch loads a subscription without tenant scoping, for the
	// background dispatcher. Includes the secret hash but never the plaintext.
	GetForDispatch(ctx context.Context, id string) (*Subscription, error)

	// RecordOutcome updates the health counters after a delivery attempt and
	// pauses the subscription once consecutive failures reach pauseThreshold.
	// Returns true when this call paused it.
	RecordOutcome(ctx context.Context, id string, success bool, reason string, pauseThreshold int) (paused bool, err error)
}

// DeliveryRepository persists the attempt ledger.
type DeliveryRepository interface {
	// Create records a new pending delivery. Duplicate (subscription_id,
	// event_id) is not an error — it means fan-out already ran for this event,
	// so the insert is skipped and created=false is returned.
	Create(ctx context.Context, d *Delivery) (created bool, err error)
	GetByID(ctx context.Context, id string) (*Delivery, error)
	ListByTenant(ctx context.Context, subscriptionID, status string, limit int) ([]Delivery, error)
	Update(ctx context.Context, d *Delivery) error

	// ClaimDue atomically claims up to limit deliveries that are due, marking
	// them IN_FLIGHT so a second dispatcher replica cannot pick up the same row.
	ClaimDue(ctx context.Context, limit int, now time.Time) ([]Delivery, error)

	// Requeue returns a claimed delivery to PENDING. Used when the process is
	// shutting down mid-flight, so the row is not left IN_FLIGHT forever.
	Requeue(ctx context.Context, id string) error

	// ReleaseStale re-queues deliveries left IN_FLIGHT by a crashed replica.
	ReleaseStale(ctx context.Context, olderThan time.Duration) (int, error)

	// ErasePayloads clears canonical bodies whose retention window has closed
	// (ED-2026-08 §8.4). The delivery record survives — only the payload goes —
	// so the delivery history remains auditable while replay is refused with
	// PAYLOAD_UNAVAILABLE_ERASURE.
	ErasePayloads(ctx context.Context, now time.Time, limit int) (int, error)
}

// AttemptRepository persists the ED-2026-08 §7.2 DeliveryAttempt records.
//
// Separate from DeliveryRepository because attempts are append-only history: one
// row per attempt, never updated after completion.
type AttemptRepository interface {
	Create(ctx context.Context, a *DeliveryAttempt) error
	Complete(ctx context.Context, a *DeliveryAttempt) error
	ListByDelivery(ctx context.Context, deliveryID string) ([]DeliveryAttempt, error)
	ListByTenant(ctx context.Context, outcomeClass string, limit int) ([]DeliveryAttempt, error)
}
