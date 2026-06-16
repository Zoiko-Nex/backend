package reconciliation

import (
	"context"
	"time"
)

// Outbox represents a transactional outbox record.
// Written in the same DB transaction as the state change to guarantee
// zero event loss even during broker failures (P0-4).
type Outbox struct {
	ID            string    `json:"id"`
	AggregateType string    `json:"aggregate_type"`
	AggregateID   string    `json:"aggregate_id"`
	EventType     string    `json:"event_type"`
	PayloadJSON   string    `json:"payload_json"`
	CreatedAt     time.Time `json:"created_at"`
	Status        string    `json:"status"`
}

// ─── Repository Interfaces ──────────────────────────────────────────────────

// ReconciliationRunRepository defines persistence operations for ReconciliationRun aggregates.
type ReconciliationRunRepository interface {
	Create(ctx context.Context, run *ReconciliationRun) error
	GetByID(ctx context.Context, tenantID, id string) (*ReconciliationRun, error)
	Update(ctx context.Context, run *ReconciliationRun) error
	ListByTenant(ctx context.Context, tenantID, status, runType string, limit int, cursor string) ([]ReconciliationRun, string, error)
	CountByStatus(ctx context.Context, tenantID string) (map[string]int, error)
}

// OutboxRepository defines persistence operations for the transactional outbox.
type OutboxRepository interface {
	Create(ctx context.Context, msg *Outbox) error
	GetPending(ctx context.Context, limit int) ([]Outbox, error)
	MarkProcessed(ctx context.Context, id string) error
}
