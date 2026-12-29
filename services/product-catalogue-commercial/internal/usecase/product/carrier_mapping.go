package product

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"zoikonex/product-catalogue-commercial/internal/domain/outbox"
	"zoikonex/product-catalogue-commercial/internal/domain/product"
)

// ErrProductNotFound: no product with that id for the caller's tenant. Another
// tenant's product is indistinguishable from a missing one.
var ErrProductNotFound = errors.New("product not found")

// CarrierMappingUsecase records a product's carrier mapping and the four facts
// that make it sellable (issue #226). Each call locks the product, applies one
// domain change, writes the mapping columns and an outbox event in one
// transaction. Sellability is never set directly.
type CarrierMappingUsecase interface {
	RecordCarrierMapping(ctx context.Context, tenantID, productID, internalSKU, carrierCode, billingCode string) (*product.Product, error)
	RecordCarrierProof(ctx context.Context, tenantID, productID, actor, reference string) (*product.Product, error)
	VerifyCarrierMapping(ctx context.Context, tenantID, productID, actor string) (*product.Product, error)
	RecordEndToEndTest(ctx context.Context, tenantID, productID, actor, result, reference string) (*product.Product, error)
	RecordCommercialApproval(ctx context.Context, tenantID, productID, actor, reference string) (*product.Product, error)
}

// AsCarrierMappingUsecase returns the carrier mapping operations of a usecase
// built by NewProductUsecase.
func AsCarrierMappingUsecase(u ProductUsecase) (CarrierMappingUsecase, bool) {
	cm, ok := u.(*productUsecase)
	return cm, ok
}

func (u *productUsecase) mutateMapping(ctx context.Context, tenantID, productID string,
	change func(p *product.Product) (*product.ProductEvent, error),
) (*product.Product, error) {
	if tenantID == "" || productID == "" {
		return nil, ErrProductNotFound
	}
	var out *product.Product
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		p, err := u.repo.GetByIDForUpdate(ctx, tenantID, productID)
		if err != nil {
			return err
		}
		if p == nil {
			return ErrProductNotFound
		}
		event, err := change(p)
		if err != nil {
			return err
		}
		if err := u.repo.UpdateCarrierMapping(ctx, p); err != nil {
			return err
		}
		// The event reports what the database computed, not only this package.
		sellable := p.Mapping.Sellable()
		event.Sellable = &sellable
		payload, _ := json.Marshal(event)
		if err := u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "Product", AggregateID: p.ProductID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		}); err != nil {
			return err
		}
		out = p
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (u *productUsecase) RecordCarrierMapping(ctx context.Context, tenantID, productID, internalSKU, carrierCode, billingCode string) (*product.Product, error) {
	return u.mutateMapping(ctx, tenantID, productID, func(p *product.Product) (*product.ProductEvent, error) {
		return p.RecordCarrierMapping(internalSKU, carrierCode, billingCode)
	})
}

func (u *productUsecase) RecordCarrierProof(ctx context.Context, tenantID, productID, actor, reference string) (*product.Product, error) {
	return u.mutateMapping(ctx, tenantID, productID, func(p *product.Product) (*product.ProductEvent, error) {
		return p.RecordCarrierProof(reference, actor, time.Now())
	})
}

func (u *productUsecase) VerifyCarrierMapping(ctx context.Context, tenantID, productID, actor string) (*product.Product, error) {
	return u.mutateMapping(ctx, tenantID, productID, func(p *product.Product) (*product.ProductEvent, error) {
		return p.VerifyCarrierMapping(actor, time.Now())
	})
}

func (u *productUsecase) RecordEndToEndTest(ctx context.Context, tenantID, productID, actor, result, reference string) (*product.Product, error) {
	return u.mutateMapping(ctx, tenantID, productID, func(p *product.Product) (*product.ProductEvent, error) {
		return p.RecordEndToEndTest(result, reference, actor, time.Now())
	})
}

func (u *productUsecase) RecordCommercialApproval(ctx context.Context, tenantID, productID, actor, reference string) (*product.Product, error) {
	return u.mutateMapping(ctx, tenantID, productID, func(p *product.Product) (*product.ProductEvent, error) {
		return p.RecordCommercialApproval(reference, actor, time.Now())
	})
}
