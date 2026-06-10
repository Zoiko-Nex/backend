package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/product-catalogue-commercial/internal/domain/offer"
)

type offerRepository struct {
	pool *pgxpool.Pool
}

func NewOfferRepository(pool *pgxpool.Pool) offer.OfferRepository {
	return &offerRepository{pool: pool}
}

func (r *offerRepository) Create(ctx context.Context, o *offer.Offer) error {
	db := GetQueryer(ctx, r.pool)
	now := time.Now().UTC()
	if o.CreatedAt.IsZero() {
		o.CreatedAt = now
	}
	if o.UpdatedAt.IsZero() {
		o.UpdatedAt = now
	}

	query := `
		INSERT INTO catalogue.offers (
			offer_id, product_id, tenant_id, brand_id, country_code, jurisdiction_code,
			offer_name, description, eligibility_rules, discount_rules, contract_rules,
			validity_days, status, catalog_version_id, policy_version_id,
			effective_from, trace_id, correlation_id, evidence_id, created_at, updated_at
		) VALUES (
			COALESCE(NULLIF($1,'')::uuid, gen_random_uuid()), $2::uuid, $3::uuid, $4::uuid, $5, $6,
			$7, $8, $9, $10, $11,
			$12, $13, $14, $15,
			$16, $17, $18, $19, $20, $21
		) RETURNING offer_id, created_at, updated_at
	`
	return db.QueryRow(ctx, query,
		o.OfferID, o.ProductID, o.TenantID, o.BrandID, o.CountryCode, o.JurisdictionCode,
		o.OfferName, o.Description, o.EligibilityRules, o.DiscountRules, o.ContractRules,
		o.ValidityDays, o.Status, o.CatalogVersionID, o.PolicyVersionID,
		o.EffectiveFrom, o.TraceID, o.CorrelationID, o.EvidenceID, o.CreatedAt, o.UpdatedAt,
	).Scan(&o.OfferID, &o.CreatedAt, &o.UpdatedAt)
}

func (r *offerRepository) GetByID(ctx context.Context, tenantID, offerID string) (*offer.Offer, error) {
	db := GetQueryer(ctx, r.pool)
	query := `
		SELECT offer_id, product_id, tenant_id, brand_id, country_code, jurisdiction_code,
		       offer_name, description, eligibility_rules, discount_rules, contract_rules,
		       validity_days, status, catalog_version_id, policy_version_id,
		       effective_from, effective_to, trace_id, correlation_id, evidence_id,
		       created_at, updated_at
		FROM catalogue.offers
		WHERE offer_id=$1::uuid AND tenant_id=$2::uuid
	`
	var o offer.Offer
	err := db.QueryRow(ctx, query, offerID, tenantID).Scan(
		&o.OfferID, &o.ProductID, &o.TenantID, &o.BrandID, &o.CountryCode, &o.JurisdictionCode,
		&o.OfferName, &o.Description, &o.EligibilityRules, &o.DiscountRules, &o.ContractRules,
		&o.ValidityDays, &o.Status, &o.CatalogVersionID, &o.PolicyVersionID,
		&o.EffectiveFrom, &o.EffectiveTo, &o.TraceID, &o.CorrelationID, &o.EvidenceID,
		&o.CreatedAt, &o.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("offer get: %w", err)
	}
	return &o, nil
}

func (r *offerRepository) Update(ctx context.Context, o *offer.Offer) error {
	db := GetQueryer(ctx, r.pool)
	o.UpdatedAt = time.Now().UTC()
	query := `
		UPDATE catalogue.offers
		SET status=$1, offer_name=$2, description=$3, validity_days=$4, updated_at=$5
		WHERE offer_id=$6::uuid AND tenant_id=$7::uuid
	`
	cmd, err := db.Exec(ctx, query,
		o.Status, o.OfferName, o.Description, o.ValidityDays, o.UpdatedAt,
		o.OfferID, o.TenantID,
	)
	if err != nil {
		return fmt.Errorf("offer update: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return errors.New("offer not found or tenant mismatch")
	}
	return nil
}

func (r *offerRepository) ListByProduct(ctx context.Context, tenantID, productID string, limit, offset int) ([]*offer.Offer, error) {
	db := GetQueryer(ctx, r.pool)
	query := `
		SELECT offer_id, product_id, tenant_id, brand_id, country_code, jurisdiction_code,
		       offer_name, description, eligibility_rules, discount_rules, contract_rules,
		       validity_days, status, catalog_version_id, policy_version_id,
		       effective_from, effective_to, trace_id, correlation_id, evidence_id,
		       created_at, updated_at
		FROM catalogue.offers
		WHERE tenant_id=$1::uuid AND product_id=$2::uuid
		ORDER BY created_at DESC
		LIMIT $3 OFFSET $4
	`
	rows, err := db.Query(ctx, query, tenantID, productID, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("offer list: %w", err)
	}
	defer rows.Close()

	var offers []*offer.Offer
	for rows.Next() {
		var o offer.Offer
		if err := rows.Scan(
			&o.OfferID, &o.ProductID, &o.TenantID, &o.BrandID, &o.CountryCode, &o.JurisdictionCode,
			&o.OfferName, &o.Description, &o.EligibilityRules, &o.DiscountRules, &o.ContractRules,
			&o.ValidityDays, &o.Status, &o.CatalogVersionID, &o.PolicyVersionID,
			&o.EffectiveFrom, &o.EffectiveTo, &o.TraceID, &o.CorrelationID, &o.EvidenceID,
			&o.CreatedAt, &o.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("offer list scan: %w", err)
		}
		offers = append(offers, &o)
	}
	return offers, rows.Err()
}
