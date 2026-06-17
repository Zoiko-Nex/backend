package rating

import (
	"context"
	"encoding/json"
	"fmt"

	domRating "zoikonex/usage-ingestion-mediation/internal/domain/rating"
	"zoikonex/usage-ingestion-mediation/internal/domain/normalised"
	"zoikonex/usage-ingestion-mediation/internal/domain/outbox"
	pgRepo "zoikonex/usage-ingestion-mediation/internal/repository/postgres"
)

type RateRequest struct {
	ProductID             string  `json:"product_id"`
	CatalogVersionID      string  `json:"catalog_version_id"`
	ChargeCode            string  `json:"charge_code"`
	AllowanceID           string  `json:"allowance_id"`
	AllowanceConsumed     float64 `json:"allowance_consumed"`
	AllowanceUnit         string  `json:"allowance_unit"`
	RatePerUnit           int64   `json:"rate_per_unit"`
	CurrencyCode          string  `json:"currency_code"`
	TaxCategory           string  `json:"tax_category"`
	TaxRateBps            int     `json:"tax_rate_bps"`
	IsBillable            bool    `json:"is_billable"`
	NonBillableReason     string  `json:"non_billable_reason"`
	PartnerCostMinorUnits int64   `json:"partner_cost_minor_units"`
	PartnerCurrencyCode   string  `json:"partner_currency_code"`
	PartnerID             string  `json:"partner_id"`
	EvidenceID            string  `json:"evidence_id"`
	RatedBy               string  `json:"rated_by"`
}

type Usecase interface {
	Rate(ctx context.Context, tenantID, normalisedID string, req RateRequest) (*domRating.RatedRecord, error)
	GetRated(ctx context.Context, tenantID, id string) (*domRating.RatedRecord, error)
	ListRated(ctx context.Context, tenantID, usageType string, isBillable *bool, limit, offset int) ([]domRating.RatedRecord, error)
}

type usecase struct {
	normRepo   normalised.Repository
	ratingRepo domRating.Repository
	outboxRepo outbox.Repository
	txMgr      *pgRepo.TxManager
}

func New(
	normRepo normalised.Repository,
	ratingRepo domRating.Repository,
	outboxRepo outbox.Repository,
	txMgr *pgRepo.TxManager,
) Usecase {
	return &usecase{normRepo: normRepo, ratingRepo: ratingRepo, outboxRepo: outboxRepo, txMgr: txMgr}
}

func (u *usecase) Rate(ctx context.Context, tenantID, normalisedID string, req RateRequest) (*domRating.RatedRecord, error) {
	var result *domRating.RatedRecord
	err := u.txMgr.WithinTransaction(ctx, func(ctx context.Context) error {
		norm, err := u.normRepo.GetByID(ctx, tenantID, normalisedID)
		if err != nil {
			return err
		}
		if norm == nil {
			return normalised.ErrNotFound
		}
		if norm.Status == normalised.StatusRated {
			return normalised.ErrAlreadyRated
		}
		if norm.Status != normalised.StatusPendingRating && norm.Status != normalised.StatusLateUsage {
			return normalised.ErrNotPendingRating
		}
		if req.CurrencyCode == "" {
			return fmt.Errorf("currency_code is required")
		}

		rated, event, err := domRating.Rate(
			normalisedID, norm.RawRecordID, tenantID, norm.BrandID, norm.JurisdictionCode,
			req.ProductID, req.CatalogVersionID, req.ChargeCode,
			req.AllowanceID, req.AllowanceUnit,
			req.CurrencyCode, req.TaxCategory,
			norm.UsageType, req.PartnerCurrencyCode, req.PartnerID,
			req.EvidenceID, req.RatedBy, norm.CorrelationID,
			req.RatePerUnit, req.PartnerCostMinorUnits,
			norm.Quantity, req.AllowanceConsumed,
			req.TaxRateBps, req.IsBillable, req.NonBillableReason,
		)
		if err != nil {
			return err
		}
		if err := u.ratingRepo.Create(ctx, rated); err != nil {
			return fmt.Errorf("store rated record: %w", err)
		}

		norm.Status = normalised.StatusRated
		norm.Version++
		if err := u.normRepo.Update(ctx, norm); err != nil {
			return fmt.Errorf("update normalised to rated: %w", err)
		}

		event.RatedID = rated.ID
		event.SubscriberID = norm.SubscriberID
		event.AccountID = norm.AccountID
		event.CustomerID = norm.CustomerID
		payload, _ := json.Marshal(event)
		_ = u.outboxRepo.Create(ctx, &outbox.OutboxEntry{
			AggregateType: "RatedRecord",
			AggregateID:   rated.ID,
			EventType:     "UsageRated",
			PayloadJSON:   payload,
			SchemaVersion: "v1",
			TenantID:      tenantID,
			BrandID:       norm.BrandID,
		})

		result = rated
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (u *usecase) GetRated(ctx context.Context, tenantID, id string) (*domRating.RatedRecord, error) {
	return u.ratingRepo.GetByID(ctx, tenantID, id)
}

func (u *usecase) ListRated(ctx context.Context, tenantID, usageType string, isBillable *bool, limit, offset int) ([]domRating.RatedRecord, error) {
	return u.ratingRepo.List(ctx, tenantID, usageType, isBillable, limit, offset)
}
