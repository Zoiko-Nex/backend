package taxdecision

import "context"

// TaxDecisionRepository defines persistence for the immutable (Class A) tax
// decision ledger. There is intentionally no Update or Delete — corrections are
// recorded as new decisions.
type TaxDecisionRepository interface {
	Create(ctx context.Context, decision *TaxDecision) error
	GetByID(ctx context.Context, tenantID, id string) (*TaxDecision, error)
	ListByAggregate(ctx context.Context, tenantID, aggregateType, aggregateID string) ([]TaxDecision, error)
	ListByTenant(ctx context.Context, tenantID, jurisdictionCode string, limit int, cursor string) ([]TaxDecision, string, error)
	// Dashboard counters.
	CountByJurisdiction(ctx context.Context, tenantID string) (map[string]int, error)
	CountFallbacks(ctx context.Context, tenantID string) (int, error)
}
