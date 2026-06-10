package product

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"zoikonex/product-catalogue-commercial/internal/domain/outbox"
	"zoikonex/product-catalogue-commercial/internal/domain/product"
	pgstore "zoikonex/product-catalogue-commercial/internal/repository/postgres"
)

type ProductUsecase interface {
	CreateProduct(ctx context.Context,
		id, tenantID, brandID, countryCode, jurisdictionCode,
		productName, productType, chargingModel, chargeStructure,
		currencyCode, taxCategory, catalogVersionID, policyVersionID,
		traceID, correlationID string,
		effectiveFrom time.Time,
	) (*product.Product, error)

	GetProduct(ctx context.Context, tenantID, productID string) (*product.Product, error)

	ListProducts(ctx context.Context, tenantID, brandID, status string, limit, offset int) ([]*product.Product, error)

	SubmitForReview(ctx context.Context, tenantID, productID string) error

	ActivateProduct(ctx context.Context, tenantID, productID string) error

	SuspendProduct(ctx context.Context, tenantID, productID, reason string) error

	RetireProduct(ctx context.Context, tenantID, productID, reason string) error
}

type productUsecase struct {
	repo       product.ProductRepository
	outboxRepo outbox.OutboxRepository
	txManager  pgstore.TxManager
}

func NewProductUsecase(repo product.ProductRepository, outboxRepo outbox.OutboxRepository, txManager pgstore.TxManager) ProductUsecase {
	return &productUsecase{repo: repo, outboxRepo: outboxRepo, txManager: txManager}
}

func (u *productUsecase) CreateProduct(ctx context.Context,
	id, tenantID, brandID, countryCode, jurisdictionCode,
	productName, productType, chargingModel, chargeStructure,
	currencyCode, taxCategory, catalogVersionID, policyVersionID,
	traceID, correlationID string,
	effectiveFrom time.Time,
) (*product.Product, error) {
	var created *product.Product
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		p := &product.Product{}
		event, err := p.Create(
			id, tenantID, brandID, countryCode, jurisdictionCode,
			productName, productType, chargingModel, chargeStructure,
			currencyCode, taxCategory, catalogVersionID, policyVersionID,
			traceID, correlationID, effectiveFrom,
		)
		if err != nil {
			return err
		}
		if err := u.repo.Create(ctx, p); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		if err := u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "Product",
			AggregateID:   p.ProductID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}); err != nil {
			return err
		}
		created = p
		return nil
	})
	return created, err
}

func (u *productUsecase) GetProduct(ctx context.Context, tenantID, productID string) (*product.Product, error) {
	return u.repo.GetByID(ctx, tenantID, productID)
}

func (u *productUsecase) ListProducts(ctx context.Context, tenantID, brandID, status string, limit, offset int) ([]*product.Product, error) {
	return u.repo.List(ctx, tenantID, brandID, status, limit, offset)
}

func (u *productUsecase) SubmitForReview(ctx context.Context, tenantID, productID string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		p, err := u.repo.GetByID(ctx, tenantID, productID)
		if err != nil {
			return err
		}
		if p == nil {
			return errors.New("product not found")
		}
		event, err := p.SubmitForReview()
		if err != nil {
			return err
		}
		if err := u.repo.Update(ctx, p); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "Product", AggregateID: p.ProductID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		})
	})
}

func (u *productUsecase) ActivateProduct(ctx context.Context, tenantID, productID string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		p, err := u.repo.GetByID(ctx, tenantID, productID)
		if err != nil {
			return err
		}
		if p == nil {
			return errors.New("product not found")
		}
		event, err := p.Activate()
		if err != nil {
			return err
		}
		if err := u.repo.Update(ctx, p); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "Product", AggregateID: p.ProductID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		})
	})
}

func (u *productUsecase) SuspendProduct(ctx context.Context, tenantID, productID, reason string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		p, err := u.repo.GetByID(ctx, tenantID, productID)
		if err != nil {
			return err
		}
		if p == nil {
			return errors.New("product not found")
		}
		event, err := p.Suspend(reason)
		if err != nil {
			return err
		}
		if err := u.repo.Update(ctx, p); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "Product", AggregateID: p.ProductID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		})
	})
}

func (u *productUsecase) RetireProduct(ctx context.Context, tenantID, productID, reason string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		p, err := u.repo.GetByID(ctx, tenantID, productID)
		if err != nil {
			return err
		}
		if p == nil {
			return errors.New("product not found")
		}
		event, err := p.Retire(reason)
		if err != nil {
			return err
		}
		if err := u.repo.Update(ctx, p); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "Product", AggregateID: p.ProductID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		})
	})
}
