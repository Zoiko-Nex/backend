package pricerule

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"zoikonex/product-catalogue-commercial/internal/domain/outbox"
	"zoikonex/product-catalogue-commercial/internal/domain/pricerule"
	pgstore "zoikonex/product-catalogue-commercial/internal/repository/postgres"
)

type PriceRuleUsecase interface {
	CreatePriceRule(ctx context.Context,
		id, productID, offerID, tenantID, brandID, countryCode, jurisdictionCode,
		currencyCode, roundingPolicyID, chargeStructure, billingPeriod,
		catalogVersionID, policyVersionID, traceID, correlationID string,
		amountMinorUnits int64,
		effectiveFrom time.Time,
		usageUnit string, usageUnitSize int64,
	) (*pricerule.PriceRule, error)

	GetPriceRule(ctx context.Context, tenantID, priceRuleID string) (*pricerule.PriceRule, error)

	ListPriceRulesByProduct(ctx context.Context, tenantID, productID string) ([]*pricerule.PriceRule, error)

	// usageUnit / usageUnitSize: optional, empty / 0 keeps the current value.
	UpdatePriceRule(ctx context.Context, tenantID, priceRuleID string, amountMinorUnits int64, currencyCode, roundingPolicyID, usageUnit string, usageUnitSize int64) error
}

type priceRuleUsecase struct {
	repo       pricerule.PriceRuleRepository
	outboxRepo outbox.OutboxRepository
	txManager  pgstore.TxManager
}

func NewPriceRuleUsecase(repo pricerule.PriceRuleRepository, outboxRepo outbox.OutboxRepository, txManager pgstore.TxManager) PriceRuleUsecase {
	return &priceRuleUsecase{repo: repo, outboxRepo: outboxRepo, txManager: txManager}
}

func (u *priceRuleUsecase) CreatePriceRule(ctx context.Context,
	id, productID, offerID, tenantID, brandID, countryCode, jurisdictionCode,
	currencyCode, roundingPolicyID, chargeStructure, billingPeriod,
	catalogVersionID, policyVersionID, traceID, correlationID string,
	amountMinorUnits int64,
	effectiveFrom time.Time,
	usageUnit string, usageUnitSize int64,
) (*pricerule.PriceRule, error) {
	var created *pricerule.PriceRule
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		pr := &pricerule.PriceRule{}
		event, err := pr.Create(
			id, productID, offerID, tenantID, brandID, countryCode, jurisdictionCode,
			currencyCode, roundingPolicyID, chargeStructure, billingPeriod,
			catalogVersionID, policyVersionID, traceID, correlationID,
			amountMinorUnits, effectiveFrom,
			usageUnit, usageUnitSize,
		)
		if err != nil {
			return err
		}
		if err := u.repo.Create(ctx, pr); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		if err := u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "PriceRule", AggregateID: pr.PriceRuleID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		}); err != nil {
			return err
		}
		created = pr
		return nil
	})
	return created, err
}

func (u *priceRuleUsecase) GetPriceRule(ctx context.Context, tenantID, priceRuleID string) (*pricerule.PriceRule, error) {
	return u.repo.GetByID(ctx, tenantID, priceRuleID)
}

func (u *priceRuleUsecase) ListPriceRulesByProduct(ctx context.Context, tenantID, productID string) ([]*pricerule.PriceRule, error) {
	return u.repo.ListByProduct(ctx, tenantID, productID)
}

func (u *priceRuleUsecase) UpdatePriceRule(ctx context.Context, tenantID, priceRuleID string, amountMinorUnits int64, currencyCode, roundingPolicyID, usageUnit string, usageUnitSize int64) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		pr, err := u.repo.GetByID(ctx, tenantID, priceRuleID)
		if err != nil {
			return err
		}
		if pr == nil {
			return errors.New("price_rule not found")
		}
		event, err := pr.Update(amountMinorUnits, currencyCode, roundingPolicyID, usageUnit, usageUnitSize)
		if err != nil {
			return err
		}
		if err := u.repo.Update(ctx, pr); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "PriceRule", AggregateID: pr.PriceRuleID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		})
	})
}
