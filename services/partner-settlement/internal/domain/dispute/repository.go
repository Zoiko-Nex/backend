package dispute

import "context"

// SettlementDisputeRepository defines persistence for SettlementDispute aggregates.
type SettlementDisputeRepository interface {
	Create(ctx context.Context, d *SettlementDispute) error
	GetByID(ctx context.Context, tenantID, id string) (*SettlementDispute, error)
	Update(ctx context.Context, d *SettlementDispute) error
	ListByTenant(ctx context.Context, tenantID, status string, limit int, cursor string) ([]SettlementDispute, string, error)
	ListByRun(ctx context.Context, tenantID, runID string, limit int) ([]SettlementDispute, error)
	CountByStatus(ctx context.Context, tenantID string) (map[string]int, error)
}
