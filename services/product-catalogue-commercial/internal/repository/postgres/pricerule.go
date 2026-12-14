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

// priceRuleColumns is the canonical SELECT list. offer_id and all nullable text
// columns are COALESCEd to '' so they scan into plain Go strings; effective_to
// stays nullable.
const priceRuleColumns = `
	price_rule_id, product_id, COALESCE(offer_id::text,''), tenant_id, brand_id,
	COALESCE(country_code,''), COALESCE(jurisdiction_code,''), amount_minor_units, currency_code,
	COALESCE(rounding_policy_id,''), charge_structure, billing_period,
	COALESCE(catalog_version_id,''), COALESCE(policy_version_id,''), effective_from, effective_to,
	COALESCE(trace_id,''), COALESCE(correlation_id,''), COALESCE(evidence_id,''), created_at, updated_at,
	COALESCE(usage_unit,''), usage_unit_size`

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
			trace_id, correlation_id, evidence_id, created_at, updated_at,
			usage_unit, usage_unit_size
		) VALUES (
			COALESCE(NULLIF($1,'')::uuid, gen_random_uuid()), $2::uuid,
			NULLIF($3,'')::uuid, $4::uuid, $5::uuid,
			$6, $7, $8, $9,
			$10, $11, $12,
			$13, $14, $15,
			$16, $17, $18, $19, $20,
			NULLIF($21,''), $22
		) RETURNING price_rule_id, created_at, updated_at
	`
	return db.QueryRow(ctx, query,
		pr.PriceRuleID, pr.ProductID,
		pr.OfferID, pr.TenantID, pr.BrandID,
		pr.CountryCode, pr.JurisdictionCode, pr.AmountMinorUnits, pr.CurrencyCode,
		pr.RoundingPolicyID, pr.ChargeStructure, pr.BillingPeriod,
		pr.CatalogVersionID, pr.PolicyVersionID, pr.EffectiveFrom,
		pr.TraceID, pr.CorrelationID, pr.EvidenceID, pr.CreatedAt, pr.UpdatedAt,
		pr.UsageUnit, pr.UsageUnitSize,
	).Scan(&pr.PriceRuleID, &pr.CreatedAt, &pr.UpdatedAt)
}

func (r *priceRuleRepository) GetByID(ctx context.Context, tenantID, priceRuleID string) (*pricerule.PriceRule, error) {
	db := GetQueryer(ctx, r.pool)
	query := `SELECT ` + priceRuleColumns + `
		FROM catalogue.price_rules
		WHERE price_rule_id=$1::uuid AND tenant_id=$2::uuid`
	var pr pricerule.PriceRule
	err := db.QueryRow(ctx, query, priceRuleID, tenantID).Scan(
		&pr.PriceRuleID, &pr.ProductID, &pr.OfferID, &pr.TenantID, &pr.BrandID,
		&pr.CountryCode, &pr.JurisdictionCode, &pr.AmountMinorUnits, &pr.CurrencyCode,
		&pr.RoundingPolicyID, &pr.ChargeStructure, &pr.BillingPeriod,
		&pr.CatalogVersionID, &pr.PolicyVersionID, &pr.EffectiveFrom, &pr.EffectiveTo,
		&pr.TraceID, &pr.CorrelationID, &pr.EvidenceID, &pr.CreatedAt, &pr.UpdatedAt,
		&pr.UsageUnit, &pr.UsageUnitSize,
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
	// A unit is written only while the row has none: once set it is fixed
	// (pricerule.ErrUsageUnitLocked), so a concurrent PATCH that read the row
	// before the unit was set cannot write it back to empty or to another value.
	query := `
		UPDATE catalogue.price_rules
		SET amount_minor_units=$1, currency_code=$2, rounding_policy_id=$3, updated_at=$4,
		    usage_unit=COALESCE(usage_unit, NULLIF($7, '')),
		    usage_unit_size=CASE WHEN usage_unit IS NULL THEN $8 ELSE usage_unit_size END
		WHERE price_rule_id=$5::uuid AND tenant_id=$6::uuid
	`
	cmd, err := db.Exec(ctx, query,
		pr.AmountMinorUnits, pr.CurrencyCode, pr.RoundingPolicyID, pr.UpdatedAt,
		pr.PriceRuleID, pr.TenantID, pr.UsageUnit, pr.UsageUnitSize,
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
	query := `SELECT ` + priceRuleColumns + `
		FROM catalogue.price_rules
		WHERE tenant_id=$1::uuid AND product_id=$2::uuid
		ORDER BY effective_from DESC`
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
		&pr.UsageUnit, &pr.UsageUnitSize,
		); err != nil {
			return nil, fmt.Errorf("price_rule list scan: %w", err)
		}
		rules = append(rules, &pr)
	}
	return rules, rows.Err()
}
