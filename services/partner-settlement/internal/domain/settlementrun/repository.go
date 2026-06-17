package settlementrun

import (
	"context"
	"time"
)

// Outbox represents a transactional outbox record.
type Outbox struct {
	ID            string    `json:"id"`
	AggregateType string    `json:"aggregate_type"`
	AggregateID   string    `json:"aggregate_id"`
	EventType     string    `json:"event_type"`
	PayloadJSON   string    `json:"payload_json"`
	CreatedAt     time.Time `json:"created_at"`
	Status        string    `json:"status"`
}

// SettlementRunRepository defines persistence for SettlementRun (PartnerStatement) aggregates.
type SettlementRunRepository interface {
	Create(ctx context.Context, run *SettlementRun) error
	GetByID(ctx context.Context, tenantID, id string) (*SettlementRun, error)
	Update(ctx context.Context, run *SettlementRun) error
	ListByTenant(ctx context.Context, tenantID, partnerID, status string, limit int, cursor string) ([]SettlementRun, string, error)
	ListByPartner(ctx context.Context, tenantID, partnerID string, limit int) ([]SettlementRun, error)
	CountByStatus(ctx context.Context, tenantID string) (map[string]int, error)
}

// OutboxRepository defines persistence for the transactional outbox.
type OutboxRepository interface {
	Create(ctx context.Context, msg *Outbox) error
	GetPending(ctx context.Context, limit int) ([]Outbox, error)
	MarkProcessed(ctx context.Context, id string) error
}
