package costline

import (
	"context"
	"time"
)

// PartnerCostLineRepository defines persistence for PartnerCostLine aggregates.
type PartnerCostLineRepository interface {
	Create(ctx context.Context, cl *PartnerCostLine) error
	GetByID(ctx context.Context, tenantID, id string) (*PartnerCostLine, error)
	Update(ctx context.Context, cl *PartnerCostLine) error
	ListByTenant(ctx context.Context, tenantID, partnerID, settlementType, status string, limit int, cursor string) ([]PartnerCostLine, string, error)
	ListByPartner(ctx context.Context, tenantID, partnerID string, limit int) ([]PartnerCostLine, error)
	SumByPartner(ctx context.Context, tenantID, partnerID, currencyCode string) (int64, error)
	SumBySettlementType(ctx context.Context, tenantID, currencyCode string) (map[string]int64, error)
	// SummariseRun sums a partner's cost lines recorded in [from, to] in
	// currencyCode, and counts its lines in that period in other currencies.
	SummariseRun(ctx context.Context, tenantID, partnerID, currencyCode string, from, to time.Time) (RunSummary, error)
}

// RunSummary is what a settlement run's close reads from its cost lines.
type RunSummary struct {
	CostMinorUnits     int64
	RevenueMinorUnits  int64
	Lines              int
	OtherCurrencyLines int
}
