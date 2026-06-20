package recommendation

import (
	"context"
)

// Repository defines the storage contract for Domain 16.
// Following P0-3, this service is the ONLY one allowed to write to these tables.
type Repository interface {
	Create(ctx context.Context, reco *Recommendation) error
	GetByID(ctx context.Context, tenantID, id string) (*Recommendation, error)
	ListByTarget(ctx context.Context, tenantID, targetType, targetID string) ([]Recommendation, error)
	UpdateStatus(ctx context.Context, tenantID, id, status, updatedBy string) error
}

// OutboxRepository defines the contract for the Transactional Outbox (P0-4).
type OutboxRepository interface {
	Create(ctx context.Context, entry *OutboxEntry) error
}

type OutboxEntry struct {
	ID            string
	AggregateType string
	AggregateID   string
	EventType     string
	PayloadJSON   []byte
	TenantID      string
	BrandID       string
	CorrelationID string
	EvidenceID    string
}
