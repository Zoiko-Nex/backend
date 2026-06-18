package outbox

import (
	"context"
	"time"
)

type OutboxEntry struct {
	ID            string
	AggregateType string
	AggregateID   string
	EventType     string
	Payload       []byte
	Status        string
	CreatedAt     time.Time
}

type Repository interface {
	Create(ctx context.Context, entry OutboxEntry) error
	GetPending(ctx context.Context, limit int) ([]OutboxEntry, error)
	MarkProcessed(ctx context.Context, id string) error
	MarkFailed(ctx context.Context, id, lastError string, maxRetries int) error
}
