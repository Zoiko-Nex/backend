package outbox

import (
	"context"
	"time"
)

type Outbox struct {
	ID            string
	AggregateType string
	AggregateID   string
	EventType     string
	PayloadJSON   string
	Status        string
	CreatedAt     time.Time
}

// OutboxRepository is the write side of the transactional outbox: Create runs
// inside the transaction that changes the aggregate. Claiming and publishing
// belong to the relay (repository/postgres.OutboxRelayStore).
type OutboxRepository interface {
	Create(ctx context.Context, msg *Outbox) error
}
