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
	RetryCount    int
	LastError     string
	SchemaVersion string
	TenantID      string
	BrandID       string
	ProcessedAt   *time.Time
	CreatedAt     time.Time
}

type OutboxRepository interface {
	Create(ctx context.Context, msg *Outbox) error
	GetPending(ctx context.Context, limit int) ([]Outbox, error)
	MarkProcessed(ctx context.Context, id string) error
}
