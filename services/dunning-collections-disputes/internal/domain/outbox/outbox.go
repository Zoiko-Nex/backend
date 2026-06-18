package outbox

import "context"

type Message struct {
	ID            string
	AggregateType string
	AggregateID   string
	EventType     string
	PayloadJSON   string
	Status        string
	SchemaVersion string
	TenantID      string
	BrandID       string
}

type Repository interface {
	Create(ctx context.Context, msg *Message) error
	// GetPending returns up to limit PENDING messages, oldest first, for the relay.
	GetPending(ctx context.Context, limit int) ([]Message, error)
	// MarkProcessed flips a message to PROCESSED once it has been published.
	MarkProcessed(ctx context.Context, id string) error
	// MarkFailed records a publish failure and increments the retry counter.
	MarkFailed(ctx context.Context, id, reason string) error
}
