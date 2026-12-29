package product

import (
	"context"

	"zoikonex/product-catalogue-commercial/internal/domain/product"
)

// Allowances records and reads what plans include.
type Allowances struct {
	products *productUsecase
	repo     product.AllowanceRepository
}

// NewAllowances works on a usecase built by NewProductUsecase.
func NewAllowances(u ProductUsecase, repo product.AllowanceRepository) (*Allowances, bool) {
	p, ok := u.(*productUsecase)
	return &Allowances{products: p, repo: repo}, ok
}

func (a *Allowances) Get(ctx context.Context, tenantID, productID string) (product.AllowanceRecord, error) {
	p, err := a.products.repo.GetByID(ctx, tenantID, productID)
	if err != nil {
		return product.AllowanceRecord{}, err
	}
	if p == nil {
		return product.AllowanceRecord{}, ErrProductNotFound
	}
	return a.repo.Allowances(ctx, tenantID, productID)
}

func (a *Allowances) Set(ctx context.Context, tenantID, productID, actor string, list []product.Allowance) (out product.AllowanceRecord, err error) {
	err = a.products.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		_, err := a.products.mutateMapping(ctx, tenantID, productID, func(p *product.Product) (*product.ProductEvent, error) {
			had, err := a.repo.Allowances(ctx, tenantID, productID)
			if err != nil {
				return nil, err
			}
			event, err := p.SetAllowances(had.Allowances, list, actor)
			if err != nil {
				return nil, err
			}
			return event, a.repo.ReplaceAllowances(ctx, p, list, actor)
		})
		if err != nil {
			return err
		}
		out, err = a.repo.Allowances(ctx, tenantID, productID)
		return err
	})
	return out, err
}
