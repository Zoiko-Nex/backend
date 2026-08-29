package outbox

import (
	"context"
	"time"
)

// Outbox is the transactional outbox envelope used by all usecases.
// Every domain mutation must write an Outbox record in the same DB transaction
// as the aggregate change — never publish directly to Kafka from handlers.
type Outbox struct {
	ID            string `json:"id"`
	AggregateType string `json:"aggregate_type"`
	AggregateID   string `json:"aggregate_id"`
	EventType     string `json:"event_type"`
	PayloadJSON   string `json:"payload_json"`
	// CausationID is the event this one was caused by, when there is one. It is
	// an envelope field (INT-EVT-002) and is optional: a domain change with no
	// upstream event has nothing to point at.
	CausationID string    `json:"causation_id,omitempty"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"created_at"`
}

// OutboxRepository is the persistence contract for the transactional outbox.
type OutboxRepository interface {
	Create(ctx context.Context, msg *Outbox) error
	GetPending(ctx context.Context, limit int) ([]Outbox, error)
	MarkProcessed(ctx context.Context, id string) error
}
