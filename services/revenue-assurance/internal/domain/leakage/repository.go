package leakage

import "context"

// LeakageCaseRepository defines persistence operations for LeakageCase aggregates.
type LeakageCaseRepository interface {
	Create(ctx context.Context, lc *LeakageCase) error
	GetByID(ctx context.Context, tenantID, id string) (*LeakageCase, error)
	Update(ctx context.Context, lc *LeakageCase) error
	ListByTenant(ctx context.Context, tenantID, status, leakageType, severity string, limit int, cursor string) ([]LeakageCase, string, error)
	ListByRun(ctx context.Context, tenantID, runID string, limit int) ([]LeakageCase, error)
	CountBySeverity(ctx context.Context, tenantID string) (map[string]int, error)
	CountByStatus(ctx context.Context, tenantID string) (map[string]int, error)
	SumLeakageByType(ctx context.Context, tenantID, currencyCode string) (map[string]int64, error)
}
