package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/usage-ingestion-mediation/internal/domain/rating"
)

type ratingRepository struct{ pool *pgxpool.Pool }

func NewRatingRepository(pool *pgxpool.Pool) rating.Repository {
	return &ratingRepository{pool: pool}
}

func (r *ratingRepository) Create(ctx context.Context, rec *rating.RatedRecord) error {
	db := GetQueryer(ctx, r.pool)
	now := time.Now().UTC()
	rec.CreatedAt = now

	return db.QueryRow(ctx, `
		INSERT INTO usage.rated_records (
			normalised_id, raw_record_id, tenant_id, brand_id, jurisdiction_code,
			is_billable, non_billable_reason,
			product_id, catalog_version_id, charge_code,
			allowance_id, allowance_consumed, allowance_unit,
			rate_per_unit, quantity_rated, charge_amount_minor_units, currency_code,
			tax_category, tax_rate_bps, tax_amount_minor_units,
			usage_type,
			partner_cost_minor_units, partner_currency_code, partner_id,
			evidence_id, rated_by, rated_at, correlation_id,
			version, created_at
		) VALUES (
			$1::uuid, $2::uuid, $3::uuid, $4::uuid, NULLIF($5,''),
			$6, NULLIF($7,''),
			NULLIF($8,'')::uuid, NULLIF($9,''), NULLIF($10,''),
			NULLIF($11,'')::uuid, $12, NULLIF($13,''),
			$14, $15, $16, $17,
			NULLIF($18,''), $19, $20,
			$21,
			$22, NULLIF($23,''), NULLIF($24,'')::uuid,
			NULLIF($25,''), $26, $27, NULLIF($28,''),
			$29, $30
		) RETURNING rated_id`,
		rec.NormalisedID, rec.RawRecordID, rec.TenantID, rec.BrandID, rec.JurisdictionCode,
		rec.IsBillable, rec.NonBillableReason,
		rec.ProductID, rec.CatalogVersionID, rec.ChargeCode,
		rec.AllowanceID, rec.AllowanceConsumed, rec.AllowanceUnit,
		rec.RatePerUnit, rec.QuantityRated, rec.ChargeAmountMinorUnits, rec.CurrencyCode,
		rec.TaxCategory, rec.TaxRateBps, rec.TaxAmountMinorUnits,
		rec.UsageType,
		rec.PartnerCostMinorUnits, rec.PartnerCurrencyCode, rec.PartnerID,
		rec.EvidenceID, rec.RatedBy, rec.RatedAt, rec.CorrelationID,
		rec.Version, now,
	).Scan(&rec.ID)
}

func (r *ratingRepository) GetByID(ctx context.Context, tenantID, id string) (*rating.RatedRecord, error) {
	db := GetQueryer(ctx, r.pool)
	rec := &rating.RatedRecord{}
	var jurisdictionCode, nonBillableReason, productID, catalogVersionID, chargeCode *string
	var allowanceID, allowanceUnit, taxCategory, partnerCurrencyCode, partnerID *string
	var evidenceID, correlationID *string
	var partnerCostMinorUnits int64

	err := db.QueryRow(ctx, `
		SELECT rated_id, normalised_id, raw_record_id, tenant_id, brand_id, jurisdiction_code,
		       is_billable, non_billable_reason,
		       product_id, catalog_version_id, charge_code,
		       allowance_id, allowance_consumed, allowance_unit,
		       rate_per_unit, quantity_rated, charge_amount_minor_units, currency_code,
		       tax_category, tax_rate_bps, tax_amount_minor_units,
		       usage_type,
		       partner_cost_minor_units, partner_currency_code, partner_id,
		       evidence_id, rated_by, rated_at, correlation_id,
		       version, created_at
		FROM usage.rated_records
		WHERE rated_id = $1::uuid AND tenant_id = $2::uuid`, id, tenantID,
	).Scan(
		&rec.ID, &rec.NormalisedID, &rec.RawRecordID, &rec.TenantID, &rec.BrandID, &jurisdictionCode,
		&rec.IsBillable, &nonBillableReason,
		&productID, &catalogVersionID, &chargeCode,
		&allowanceID, &rec.AllowanceConsumed, &allowanceUnit,
		&rec.RatePerUnit, &rec.QuantityRated, &rec.ChargeAmountMinorUnits, &rec.CurrencyCode,
		&taxCategory, &rec.TaxRateBps, &rec.TaxAmountMinorUnits,
		&rec.UsageType,
		&partnerCostMinorUnits, &partnerCurrencyCode, &partnerID,
		&evidenceID, &rec.RatedBy, &rec.RatedAt, &correlationID,
		&rec.Version, &rec.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec.PartnerCostMinorUnits = partnerCostMinorUnits
	deref(jurisdictionCode, &rec.JurisdictionCode)
	deref(nonBillableReason, &rec.NonBillableReason)
	deref(productID, &rec.ProductID)
	deref(catalogVersionID, &rec.CatalogVersionID)
	deref(chargeCode, &rec.ChargeCode)
	deref(allowanceID, &rec.AllowanceID)
	deref(allowanceUnit, &rec.AllowanceUnit)
	deref(taxCategory, &rec.TaxCategory)
	deref(partnerCurrencyCode, &rec.PartnerCurrencyCode)
	deref(partnerID, &rec.PartnerID)
	deref(evidenceID, &rec.EvidenceID)
	deref(correlationID, &rec.CorrelationID)
	return rec, nil
}

func (r *ratingRepository) GetByNormalisedID(ctx context.Context, tenantID, normalisedID string) (*rating.RatedRecord, error) {
	db := GetQueryer(ctx, r.pool)
	var id string
	err := db.QueryRow(ctx, `
		SELECT rated_id FROM usage.rated_records
		WHERE normalised_id = $1::uuid AND tenant_id = $2::uuid LIMIT 1`,
		normalisedID, tenantID,
	).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return r.GetByID(ctx, tenantID, id)
}

func (r *ratingRepository) List(ctx context.Context, tenantID, usageType string, isBillable *bool, limit, offset int) ([]rating.RatedRecord, error) {
	db := GetQueryer(ctx, r.pool)
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	query := `SELECT rated_id, normalised_id, raw_record_id, tenant_id,
	                 is_billable, usage_type,
	                 charge_amount_minor_units, currency_code,
	                 tax_amount_minor_units, rated_at, created_at, version
	          FROM usage.rated_records WHERE tenant_id = $1::uuid`
	args := []any{tenantID}
	n := 2
	if usageType != "" {
		query += fmt.Sprintf(` AND usage_type = $%d`, n)
		args = append(args, usageType)
		n++
	}
	if isBillable != nil {
		query += fmt.Sprintf(` AND is_billable = $%d`, n)
		args = append(args, *isBillable)
		n++
	}
	query += fmt.Sprintf(` ORDER BY rated_at DESC LIMIT $%d OFFSET $%d`, n, n+1)
	args = append(args, limit, offset)

	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []rating.RatedRecord
	for rows.Next() {
		var rec rating.RatedRecord
		if err := rows.Scan(
			&rec.ID, &rec.NormalisedID, &rec.RawRecordID, &rec.TenantID,
			&rec.IsBillable, &rec.UsageType,
			&rec.ChargeAmountMinorUnits, &rec.CurrencyCode,
			&rec.TaxAmountMinorUnits, &rec.RatedAt, &rec.CreatedAt, &rec.Version,
		); err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}
