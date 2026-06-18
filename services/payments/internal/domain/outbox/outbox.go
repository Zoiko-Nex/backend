package outbox

import (
	"context"
	"time"
)

// Outbox is a transactional outbox record (ZN-ADR-010). It is written in the
// same DB transaction as the state change it describes, then relayed to Kafka
// by the outbox poller — guaranteeing at-least-once, zero-loss delivery.
//
// Architecture rule: domain events are NEVER published directly from HTTP/gRPC
// handlers; they always travel through this outbox.
type Outbox struct {
	ID            string    `json:"id"`
	AggregateType string    `json:"aggregate_type"`
	AggregateID   string    `json:"aggregate_id"`
	EventType     string    `json:"event_type"`
	PayloadJSON   string    `json:"payload_json"`
	CreatedAt     time.Time `json:"created_at"`
	Status        string    `json:"status"`
}

// Repository defines persistence for the transactional outbox.
type Repository interface {
	Create(ctx context.Context, msg *Outbox) error
	GetPending(ctx context.Context, limit int) ([]Outbox, error)
	MarkProcessed(ctx context.Context, id string) error
}
