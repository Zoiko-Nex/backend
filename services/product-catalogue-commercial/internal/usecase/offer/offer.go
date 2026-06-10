package offer

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"zoikonex/product-catalogue-commercial/internal/domain/offer"
	"zoikonex/product-catalogue-commercial/internal/domain/outbox"
	pgstore "zoikonex/product-catalogue-commercial/internal/repository/postgres"
)

type OfferUsecase interface {
	CreateOffer(ctx context.Context,
		id, productID, tenantID, brandID, countryCode, jurisdictionCode,
		offerName, description, eligibilityRules, discountRules, contractRules,
		catalogVersionID, policyVersionID, traceID, correlationID string,
		validityDays int,
		effectiveFrom time.Time,
	) (*offer.Offer, error)

	GetOffer(ctx context.Context, tenantID, offerID string) (*offer.Offer, error)

	ListOffersByProduct(ctx context.Context, tenantID, productID string, limit, offset int) ([]*offer.Offer, error)

	ActivateOffer(ctx context.Context, tenantID, offerID string) error

	ExpireOffer(ctx context.Context, tenantID, offerID string) error

	RetireOffer(ctx context.Context, tenantID, offerID, reason string) error
}

type offerUsecase struct {
	repo       offer.OfferRepository
	outboxRepo outbox.OutboxRepository
	txManager  pgstore.TxManager
}

func NewOfferUsecase(repo offer.OfferRepository, outboxRepo outbox.OutboxRepository, txManager pgstore.TxManager) OfferUsecase {
	return &offerUsecase{repo: repo, outboxRepo: outboxRepo, txManager: txManager}
}

func (u *offerUsecase) CreateOffer(ctx context.Context,
	id, productID, tenantID, brandID, countryCode, jurisdictionCode,
	offerName, description, eligibilityRules, discountRules, contractRules,
	catalogVersionID, policyVersionID, traceID, correlationID string,
	validityDays int,
	effectiveFrom time.Time,
) (*offer.Offer, error) {
	var created *offer.Offer
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		o := &offer.Offer{}
		event, err := o.Create(
			id, productID, tenantID, brandID, countryCode, jurisdictionCode,
			offerName, description, eligibilityRules, discountRules, contractRules,
			catalogVersionID, policyVersionID, traceID, correlationID,
			validityDays, effectiveFrom,
		)
		if err != nil {
			return err
		}
		if err := u.repo.Create(ctx, o); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		if err := u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "Offer", AggregateID: o.OfferID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		}); err != nil {
			return err
		}
		created = o
		return nil
	})
	return created, err
}

func (u *offerUsecase) GetOffer(ctx context.Context, tenantID, offerID string) (*offer.Offer, error) {
	return u.repo.GetByID(ctx, tenantID, offerID)
}

func (u *offerUsecase) ListOffersByProduct(ctx context.Context, tenantID, productID string, limit, offset int) ([]*offer.Offer, error) {
	return u.repo.ListByProduct(ctx, tenantID, productID, limit, offset)
}

func (u *offerUsecase) ActivateOffer(ctx context.Context, tenantID, offerID string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		o, err := u.repo.GetByID(ctx, tenantID, offerID)
		if err != nil {
			return err
		}
		if o == nil {
			return errors.New("offer not found")
		}
		event, err := o.Activate()
		if err != nil {
			return err
		}
		if err := u.repo.Update(ctx, o); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "Offer", AggregateID: o.OfferID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		})
	})
}

func (u *offerUsecase) ExpireOffer(ctx context.Context, tenantID, offerID string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		o, err := u.repo.GetByID(ctx, tenantID, offerID)
		if err != nil {
			return err
		}
		if o == nil {
			return errors.New("offer not found")
		}
		event, err := o.Expire()
		if err != nil {
			return err
		}
		if err := u.repo.Update(ctx, o); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "Offer", AggregateID: o.OfferID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		})
	})
}

func (u *offerUsecase) RetireOffer(ctx context.Context, tenantID, offerID, reason string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		o, err := u.repo.GetByID(ctx, tenantID, offerID)
		if err != nil {
			return err
		}
		if o == nil {
			return errors.New("offer not found")
		}
		event, err := o.Retire(reason)
		if err != nil {
			return err
		}
		if err := u.repo.Update(ctx, o); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "Offer", AggregateID: o.OfferID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		})
	})
}
