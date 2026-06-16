package costline

import "context"

// PartnerCostLineRepository defines persistence for PartnerCostLine aggregates.
type PartnerCostLineRepository interface {
	Create(ctx context.Context, cl *PartnerCostLine) error
	GetByID(ctx context.Context, tenantID, id string) (*PartnerCostLine, error)
	Update(ctx context.Context, cl *PartnerCostLine) error
	ListByTenant(ctx context.Context, tenantID, partnerID, settlementType, status string, limit int, cursor string) ([]PartnerCostLine, string, error)
	ListByPartner(ctx context.Context, tenantID, partnerID string, limit int) ([]PartnerCostLine, error)
	SumByPartner(ctx context.Context, tenantID, partnerID, currencyCode string) (int64, error)
	SumBySettlementType(ctx context.Context, tenantID, currencyCode string) (map[string]int64, error)
}
