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
}
