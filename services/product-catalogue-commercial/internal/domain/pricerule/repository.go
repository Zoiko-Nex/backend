package pricerule

import "context"

type PriceRuleRepository interface {
	Create(ctx context.Context, pr *PriceRule) error
	GetByID(ctx context.Context, tenantID, priceRuleID string) (*PriceRule, error)
	Update(ctx context.Context, pr *PriceRule) error
	ListByProduct(ctx context.Context, tenantID, productID string) ([]*PriceRule, error)
}
