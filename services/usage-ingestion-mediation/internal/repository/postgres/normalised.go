package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/usage-ingestion-mediation/internal/domain/normalised"
)

type normalisedRepository struct{ pool *pgxpool.Pool }

func NewNormalisedRepository(pool *pgxpool.Pool) normalised.Repository {
	return &normalisedRepository{pool: pool}
}

func (r *normalisedRepository) Create(ctx context.Context, rec *normalised.NormalisedRecord) error {
	db := GetQueryer(ctx, r.pool)
	now := time.Now().UTC()
	rec.CreatedAt = now
	rec.UpdatedAt = now

	return db.QueryRow(ctx, `
		INSERT INTO usage.normalised_records (
			raw_record_id, tenant_id, brand_id, data_residency_region, jurisdiction_code,
			subscriber_id, account_id, customer_id,
			product_id, catalog_version_id,
			usage_type, charging_model,
			quantity, quantity_unit,
			usage_start_at, usage_end_at,
			status, correlation_id, causation_id, trace_id, evidence_id,
			version, created_at, updated_at
		) VALUES (
			$1::uuid, $2::uuid, $3::uuid, $4, $5,
			$6::uuid, $7::uuid, $8::uuid,
			NULLIF($9,'')::uuid, $10,
			$11, $12,
			$13, $14,
			$15, $16,
			$17, NULLIF($18,''), NULLIF($19,''), NULLIF($20,''), NULLIF($21,''),
			$22, $23, $24
		) RETURNING normalised_id`,
		rec.RawRecordID, rec.TenantID, rec.BrandID, rec.DataResidencyRegion, rec.JurisdictionCode,
		rec.SubscriberID, rec.AccountID, rec.CustomerID,
		rec.ProductID, rec.CatalogVersionID,
		rec.UsageType, rec.ChargingModel,
		rec.Quantity, rec.QuantityUnit,
		rec.UsageStartAt, rec.UsageEndAt,
		rec.Status, rec.CorrelationID, rec.CausationID, rec.TraceID, rec.EvidenceID,
		rec.Version, now, now,
	).Scan(&rec.ID)
}

func (r *normalisedRepository) GetByID(ctx context.Context, tenantID, id string) (*normalised.NormalisedRecord, error) {
	db := GetQueryer(ctx, r.pool)
	rec := &normalised.NormalisedRecord{}
	var productID, correlationID, causationID, traceID, evidenceID *string

	err := db.QueryRow(ctx, `
		SELECT normalised_id, raw_record_id, tenant_id, brand_id,
		       data_residency_region, jurisdiction_code,
		       subscriber_id, account_id, customer_id,
		       product_id, catalog_version_id,
		       usage_type, charging_model, quantity, quantity_unit,
		       usage_start_at, usage_end_at, status,
		       correlation_id, causation_id, trace_id, evidence_id,
		       version, created_at, updated_at
		FROM usage.normalised_records
		WHERE normalised_id = $1::uuid AND tenant_id = $2::uuid`, id, tenantID,
	).Scan(
		&rec.ID, &rec.RawRecordID, &rec.TenantID, &rec.BrandID,
		&rec.DataResidencyRegion, &rec.JurisdictionCode,
		&rec.SubscriberID, &rec.AccountID, &rec.CustomerID,
		&productID, &rec.CatalogVersionID,
		&rec.UsageType, &rec.ChargingModel, &rec.Quantity, &rec.QuantityUnit,
		&rec.UsageStartAt, &rec.UsageEndAt, &rec.Status,
		&correlationID, &causationID, &traceID, &evidenceID,
		&rec.Version, &rec.CreatedAt, &rec.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	deref(productID, &rec.ProductID)
	deref(correlationID, &rec.CorrelationID)
	deref(causationID, &rec.CausationID)
	deref(traceID, &rec.TraceID)
	deref(evidenceID, &rec.EvidenceID)
	return rec, nil
}

func (r *normalisedRepository) Update(ctx context.Context, rec *normalised.NormalisedRecord) error {
	db := GetQueryer(ctx, r.pool)
	rec.UpdatedAt = time.Now().UTC()
	tag, err := db.Exec(ctx, `
		UPDATE usage.normalised_records
		SET status = $1, version = version + 1, updated_at = $2
		WHERE normalised_id = $3::uuid AND tenant_id = $4::uuid AND version = $5`,
		rec.Status, rec.UpdatedAt, rec.ID, rec.TenantID, rec.Version-1,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return normalised.ErrNotFound
	}
	return nil
}

func (r *normalisedRepository) List(ctx context.Context, tenantID, status, usageType string, limit, offset int) ([]normalised.NormalisedRecord, error) {
	db := GetQueryer(ctx, r.pool)
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	query := `SELECT normalised_id, raw_record_id, tenant_id,
	                 subscriber_id, account_id, usage_type,
	                 quantity, quantity_unit, status, created_at, updated_at, version
	          FROM usage.normalised_records WHERE tenant_id = $1::uuid`
	args := []any{tenantID}
	n := 2
	if status != "" {
		query += fmt.Sprintf(` AND status = $%d`, n)
		args = append(args, status)
		n++
	}
	if usageType != "" {
		query += fmt.Sprintf(` AND usage_type = $%d`, n)
		args = append(args, usageType)
		n++
	}
	query += fmt.Sprintf(` ORDER BY created_at DESC LIMIT $%d OFFSET $%d`, n, n+1)
	args = append(args, limit, offset)

	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []normalised.NormalisedRecord
	for rows.Next() {
		var rec normalised.NormalisedRecord
		if err := rows.Scan(
			&rec.ID, &rec.RawRecordID, &rec.TenantID,
			&rec.SubscriberID, &rec.AccountID, &rec.UsageType,
			&rec.Quantity, &rec.QuantityUnit, &rec.Status,
			&rec.CreatedAt, &rec.UpdatedAt, &rec.Version,
		); err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (r *normalisedRepository) GetByRawRecordID(ctx context.Context, tenantID, rawRecordID string) (*normalised.NormalisedRecord, error) {
	db := GetQueryer(ctx, r.pool)
	rec := &normalised.NormalisedRecord{}
	var productID, correlationID, causationID, traceID, evidenceID *string

	err := db.QueryRow(ctx, `
		SELECT normalised_id, raw_record_id, tenant_id, brand_id,
		       data_residency_region, jurisdiction_code,
		       subscriber_id, account_id, customer_id,
		       product_id, catalog_version_id,
		       usage_type, charging_model, quantity, quantity_unit,
		       usage_start_at, usage_end_at, status,
		       correlation_id, causation_id, trace_id, evidence_id,
		       version, created_at, updated_at
		FROM usage.normalised_records
		WHERE raw_record_id = $1::uuid AND tenant_id = $2::uuid`, rawRecordID, tenantID,
	).Scan(
		&rec.ID, &rec.RawRecordID, &rec.TenantID, &rec.BrandID,
		&rec.DataResidencyRegion, &rec.JurisdictionCode,
		&rec.SubscriberID, &rec.AccountID, &rec.CustomerID,
		&productID, &rec.CatalogVersionID,
		&rec.UsageType, &rec.ChargingModel, &rec.Quantity, &rec.QuantityUnit,
		&rec.UsageStartAt, &rec.UsageEndAt, &rec.Status,
		&correlationID, &causationID, &traceID, &evidenceID,
		&rec.Version, &rec.CreatedAt, &rec.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	deref(productID, &rec.ProductID)
	deref(correlationID, &rec.CorrelationID)
	deref(causationID, &rec.CausationID)
	deref(traceID, &rec.TraceID)
	deref(evidenceID, &rec.EvidenceID)
	return rec, nil
}
