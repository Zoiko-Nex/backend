package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/product-catalogue-commercial/internal/domain/pricerule"
)

type priceRuleRepository struct {
	pool *pgxpool.Pool
}

func NewPriceRuleRepository(pool *pgxpool.Pool) pricerule.PriceRuleRepository {
	return &priceRuleRepository{pool: pool}
}

func (r *priceRuleRepository) Create(ctx context.Context, pr *pricerule.PriceRule) error {
	db := GetQueryer(ctx, r.pool)
	now := time.Now().UTC()
	if pr.CreatedAt.IsZero() {
		pr.CreatedAt = now
	}
	if pr.UpdatedAt.IsZero() {
		pr.UpdatedAt = now
	}

	query := `
		INSERT INTO catalogue.price_rules (
			price_rule_id, product_id, offer_id, tenant_id, brand_id,
			country_code, jurisdiction_code, amount_minor_units, currency_code,
			rounding_policy_id, charge_structure, billing_period,
			catalog_version_id, policy_version_id, effective_from,
			trace_id, correlation_id, evidence_id, created_at, updated_at
		) VALUES (
			COALESCE(NULLIF($1,'')::uuid, gen_random_uuid()), $2::uuid,
			NULLIF($3,'')::uuid, $4::uuid, $5::uuid,
			$6, $7, $8, $9,
			$10, $11, $12,
			$13, $14, $15,
			$16, $17, $18, $19, $20
		) RETURNING price_rule_id, created_at, updated_at
	`
	return db.QueryRow(ctx, query,
		pr.PriceRuleID, pr.ProductID,
		pr.OfferID, pr.TenantID, pr.BrandID,
		pr.CountryCode, pr.JurisdictionCode, pr.AmountMinorUnits, pr.CurrencyCode,
		pr.RoundingPolicyID, pr.ChargeStructure, pr.BillingPeriod,
		pr.CatalogVersionID, pr.PolicyVersionID, pr.EffectiveFrom,
		pr.TraceID, pr.CorrelationID, pr.EvidenceID, pr.CreatedAt, pr.UpdatedAt,
	).Scan(&pr.PriceRuleID, &pr.CreatedAt, &pr.UpdatedAt)
}

func (r *priceRuleRepository) GetByID(ctx context.Context, tenantID, priceRuleID string) (*pricerule.PriceRule, error) {
	db := GetQueryer(ctx, r.pool)
	query := `
		SELECT price_rule_id, product_id, COALESCE(offer_id::text,''), tenant_id, brand_id,
		       country_code, jurisdiction_code, amount_minor_units, currency_code,
		       rounding_policy_id, charge_structure, billing_period,
		       catalog_version_id, policy_version_id, effective_from, effective_to,
		       trace_id, correlation_id, evidence_id, created_at, updated_at
		FROM catalogue.price_rules
		WHERE price_rule_id=$1::uuid AND tenant_id=$2::uuid
	`
	var pr pricerule.PriceRule
	err := db.QueryRow(ctx, query, priceRuleID, tenantID).Scan(
		&pr.PriceRuleID, &pr.ProductID, &pr.OfferID, &pr.TenantID, &pr.BrandID,
		&pr.CountryCode, &pr.JurisdictionCode, &pr.AmountMinorUnits, &pr.CurrencyCode,
		&pr.RoundingPolicyID, &pr.ChargeStructure, &pr.BillingPeriod,
		&pr.CatalogVersionID, &pr.PolicyVersionID, &pr.EffectiveFrom, &pr.EffectiveTo,
		&pr.TraceID, &pr.CorrelationID, &pr.EvidenceID, &pr.CreatedAt, &pr.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("price_rule get: %w", err)
	}
	return &pr, nil
}

func (r *priceRuleRepository) Update(ctx context.Context, pr *pricerule.PriceRule) error {
	db := GetQueryer(ctx, r.pool)
	pr.UpdatedAt = time.Now().UTC()
	query := `
		UPDATE catalogue.price_rules
		SET amount_minor_units=$1, currency_code=$2, rounding_policy_id=$3, updated_at=$4
		WHERE price_rule_id=$5::uuid AND tenant_id=$6::uuid
	`
	cmd, err := db.Exec(ctx, query,
		pr.AmountMinorUnits, pr.CurrencyCode, pr.RoundingPolicyID, pr.UpdatedAt,
		pr.PriceRuleID, pr.TenantID,
	)
	if err != nil {
		return fmt.Errorf("price_rule update: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return errors.New("price_rule not found or tenant mismatch")
	}
	return nil
}

func (r *priceRuleRepository) ListByProduct(ctx context.Context, tenantID, productID string) ([]*pricerule.PriceRule, error) {
	db := GetQueryer(ctx, r.pool)
	query := `
		SELECT price_rule_id, product_id, COALESCE(offer_id::text,''), tenant_id, brand_id,
		       country_code, jurisdiction_code, amount_minor_units, currency_code,
		       rounding_policy_id, charge_structure, billing_period,
		       catalog_version_id, policy_version_id, effective_from, effective_to,
		       trace_id, correlation_id, evidence_id, created_at, updated_at
		FROM catalogue.price_rules
		WHERE tenant_id=$1::uuid AND product_id=$2::uuid
		ORDER BY effective_from DESC
	`
	rows, err := db.Query(ctx, query, tenantID, productID)
	if err != nil {
		return nil, fmt.Errorf("price_rule list: %w", err)
	}
	defer rows.Close()

	var rules []*pricerule.PriceRule
	for rows.Next() {
		var pr pricerule.PriceRule
		if err := rows.Scan(
			&pr.PriceRuleID, &pr.ProductID, &pr.OfferID, &pr.TenantID, &pr.BrandID,
			&pr.CountryCode, &pr.JurisdictionCode, &pr.AmountMinorUnits, &pr.CurrencyCode,
			&pr.RoundingPolicyID, &pr.ChargeStructure, &pr.BillingPeriod,
			&pr.CatalogVersionID, &pr.PolicyVersionID, &pr.EffectiveFrom, &pr.EffectiveTo,
			&pr.TraceID, &pr.CorrelationID, &pr.EvidenceID, &pr.CreatedAt, &pr.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("price_rule list scan: %w", err)
		}
		rules = append(rules, &pr)
	}
	return rules, rows.Err()
}
