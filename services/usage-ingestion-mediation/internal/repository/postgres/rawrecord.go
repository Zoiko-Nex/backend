package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/usage-ingestion-mediation/internal/domain/rawrecord"
)

type rawRecordRepository struct{ pool *pgxpool.Pool }

func NewRawRecordRepository(pool *pgxpool.Pool) rawrecord.Repository {
	return &rawRecordRepository{pool: pool}
}

func nilStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func deref(src *string, dst *string) {
	if src != nil {
		*dst = *src
	}
}

func (r *rawRecordRepository) Create(ctx context.Context, rec *rawrecord.RawRecord) error {
	db := GetQueryer(ctx, r.pool)
	now := time.Now().UTC()
	rec.ReceivedAt = now
	rec.CreatedAt = now

	return db.QueryRow(ctx, `
		INSERT INTO usage.raw_records (
			tenant_id, brand_id, data_residency_region, jurisdiction_code,
			source_type, source_system, feed_batch_id, external_record_id,
			msisdn, imsi, iccid, subscriber_id, account_id, customer_id,
			usage_start_at, usage_end_at, received_at,
			raw_payload, raw_payload_format, status,
			correlation_id, causation_id, trace_id, evidence_id,
			version, created_by, created_at,
			quantity, quantity_unit, product_id, catalog_version_id, charging_model
		) VALUES (
			$1::uuid, $2::uuid, $3, NULLIF($4,''),
			$5, $6, NULLIF($7,''), NULLIF($8,''),
			NULLIF($9,''), NULLIF($10,''), NULLIF($11,''),
			NULLIF($12,'')::uuid, NULLIF($13,'')::uuid, NULLIF($14,'')::uuid,
			$15, $16, $17,
			$18, $19, $20,
			NULLIF($21,''), NULLIF($22,''), NULLIF($23,''), NULLIF($24,''),
			$25, $26, $27,
			$28, NULLIF($29,''), NULLIF($30,'')::uuid, NULLIF($31,''), NULLIF($32,'')
		) RETURNING raw_record_id`,
		rec.TenantID, rec.BrandID, rec.DataResidencyRegion, rec.JurisdictionCode,
		rec.SourceType, rec.SourceSystem, rec.FeedBatchID, rec.ExternalRecordID,
		rec.MSISDN, rec.IMSI, rec.ICCID,
		rec.SubscriberID, rec.AccountID, rec.CustomerID,
		rec.UsageStartAt, rec.UsageEndAt, now,
		rec.RawPayload, rec.RawPayloadFormat, rec.Status,
		rec.CorrelationID, rec.CausationID, rec.TraceID, rec.EvidenceID,
		rec.Version, rec.CreatedBy, now,
		rec.Quantity, rec.QuantityUnit, rec.ProductID, rec.CatalogVersionID, rec.ChargingModel,
	).Scan(&rec.ID)
}

func (r *rawRecordRepository) GetByID(ctx context.Context, tenantID, id string) (*rawrecord.RawRecord, error) {
	db := GetQueryer(ctx, r.pool)
	rec := &rawrecord.RawRecord{}
	var jurisdictionCode, feedBatchID, externalRecordID, msisdn, imsi, iccid *string
	var subscriberID, accountID, customerID, correlationID, causationID, traceID, evidenceID *string
	var quantityUnit, productID, catalogVersionID, chargingModel *string
	var rawPayload []byte

	err := db.QueryRow(ctx, `
		SELECT raw_record_id, tenant_id, brand_id, data_residency_region, jurisdiction_code,
		       source_type, source_system, feed_batch_id, external_record_id,
		       msisdn, imsi, iccid, subscriber_id, account_id, customer_id,
		       usage_start_at, usage_end_at, received_at,
		       raw_payload, raw_payload_format, status,
		       correlation_id, causation_id, trace_id, evidence_id,
		       version, created_by, created_at,
		       quantity::float8, quantity_unit, product_id::text, catalog_version_id, charging_model
		FROM usage.raw_records
		WHERE raw_record_id = $1::uuid AND tenant_id = $2::uuid`, id, tenantID,
	).Scan(
		&rec.ID, &rec.TenantID, &rec.BrandID, &rec.DataResidencyRegion, &jurisdictionCode,
		&rec.SourceType, &rec.SourceSystem, &feedBatchID, &externalRecordID,
		&msisdn, &imsi, &iccid, &subscriberID, &accountID, &customerID,
		&rec.UsageStartAt, &rec.UsageEndAt, &rec.ReceivedAt,
		&rawPayload, &rec.RawPayloadFormat, &rec.Status,
		&correlationID, &causationID, &traceID, &evidenceID,
		&rec.Version, &rec.CreatedBy, &rec.CreatedAt,
		&rec.Quantity, &quantityUnit, &productID, &catalogVersionID, &chargingModel,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec.RawPayload = json.RawMessage(rawPayload)
	deref(jurisdictionCode, &rec.JurisdictionCode)
	deref(feedBatchID, &rec.FeedBatchID)
	deref(externalRecordID, &rec.ExternalRecordID)
	deref(msisdn, &rec.MSISDN)
	deref(imsi, &rec.IMSI)
	deref(iccid, &rec.ICCID)
	deref(subscriberID, &rec.SubscriberID)
	deref(accountID, &rec.AccountID)
	deref(customerID, &rec.CustomerID)
	deref(correlationID, &rec.CorrelationID)
	deref(causationID, &rec.CausationID)
	deref(traceID, &rec.TraceID)
	deref(evidenceID, &rec.EvidenceID)
	deref(quantityUnit, &rec.QuantityUnit)
	deref(productID, &rec.ProductID)
	deref(catalogVersionID, &rec.CatalogVersionID)
	deref(chargingModel, &rec.ChargingModel)
	return rec, nil
}

func (r *rawRecordRepository) Update(ctx context.Context, rec *rawrecord.RawRecord) error {
	db := GetQueryer(ctx, r.pool)
	tag, err := db.Exec(ctx, `
		UPDATE usage.raw_records SET status = $1, version = version + 1
		WHERE raw_record_id = $2::uuid AND tenant_id = $3::uuid AND version = $4`,
		rec.Status, rec.ID, rec.TenantID, rec.Version-1,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return rawrecord.ErrNotFound
	}
	return nil
}

func (r *rawRecordRepository) List(ctx context.Context, tenantID, status string, limit, offset int) ([]rawrecord.RawRecord, error) {
	db := GetQueryer(ctx, r.pool)
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	query := `SELECT raw_record_id, tenant_id, source_type, source_system,
	                 external_record_id, msisdn, subscriber_id, usage_start_at,
	                 status, received_at, created_at, version
	          FROM usage.raw_records WHERE tenant_id = $1::uuid`
	args := []any{tenantID}
	n := 2
	if status != "" {
		query += fmt.Sprintf(` AND status = $%d`, n)
		args = append(args, status)
		n++
	}
	query += fmt.Sprintf(` ORDER BY received_at DESC LIMIT $%d OFFSET $%d`, n, n+1)
	args = append(args, limit, offset)

	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []rawrecord.RawRecord
	for rows.Next() {
		var rec rawrecord.RawRecord
		var externalRecordID, msisdn, subscriberID *string
		if err := rows.Scan(
			&rec.ID, &rec.TenantID, &rec.SourceType, &rec.SourceSystem,
			&externalRecordID, &msisdn, &subscriberID, &rec.UsageStartAt,
			&rec.Status, &rec.ReceivedAt, &rec.CreatedAt, &rec.Version,
		); err != nil {
			return nil, err
		}
		deref(externalRecordID, &rec.ExternalRecordID)
		deref(msisdn, &rec.MSISDN)
		deref(subscriberID, &rec.SubscriberID)
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (r *rawRecordRepository) IsDuplicate(ctx context.Context, tenantID, externalRecordID string) (bool, error) {
	if externalRecordID == "" {
		return false, nil
	}
	db := GetQueryer(ctx, r.pool)
	var count int
	err := db.QueryRow(ctx, `
		SELECT COUNT(*) FROM usage.dedup_store
		WHERE tenant_id = $1::uuid AND external_record_id = $2
		  AND expires_at > NOW()`, tenantID, externalRecordID,
	).Scan(&count)
	return count > 0, err
}

func (r *rawRecordRepository) StoreDedupEntry(ctx context.Context, tenantID, externalRecordID, rawRecordID string) error {
	if externalRecordID == "" {
		return nil
	}
	db := GetQueryer(ctx, r.pool)
	_, err := db.Exec(ctx, `
		INSERT INTO usage.dedup_store (tenant_id, external_record_id, raw_record_id)
		VALUES ($1::uuid, $2, $3::uuid)
		ON CONFLICT (tenant_id, external_record_id) DO NOTHING`,
		tenantID, externalRecordID, rawRecordID,
	)
	return err
}
