package product

import (
	"context"
	"errors"
)

var (
	// ErrDuplicateInternalSKU: another product of the same tenant and brand
	// already has this internal SKU.
	ErrDuplicateInternalSKU = errors.New("another product of this brand already has this internal_sku")
	// ErrMappingRejected: the database refused the carrier mapping change
	// (migration 000004 constraints and triggers).
	ErrMappingRejected = errors.New("the carrier mapping change was refused by the catalogue's data rules")
)

type ProductRepository interface {
	Create(ctx context.Context, p *Product) error
	GetByID(ctx context.Context, tenantID, productID string) (*Product, error)
	Update(ctx context.Context, p *Product) error
	List(ctx context.Context, tenantID, brandID, status string, limit, offset int) ([]*Product, error)

	// GetByIDForUpdate is GetByID with the row locked until the transaction
	// ends. It must run inside a transaction.
	GetByIDForUpdate(ctx context.Context, tenantID, productID string) (*Product, error)
	// UpdateCarrierMapping writes p.Mapping only (issue #226) and refreshes
	// p.Mapping.StoredSellable from the database's generated column.
	UpdateCarrierMapping(ctx context.Context, p *Product) error
}
