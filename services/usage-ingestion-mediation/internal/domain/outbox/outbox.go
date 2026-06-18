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
	PayloadJSON   []byte
	Status        string
	SchemaVersion string
	TenantID      string
	BrandID       string
	CreatedAt     time.Time
}

type Repository interface {
	Create(ctx context.Context, e *OutboxEntry) error
	GetPending(ctx context.Context, limit int) ([]OutboxEntry, error)
	MarkProcessed(ctx context.Context, id string) error
}
