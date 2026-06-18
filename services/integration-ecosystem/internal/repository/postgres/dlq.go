package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/integration-ecosystem/internal/domain/dlq"
)

type dlqRepository struct {
	pool *pgxpool.Pool
}

func NewDLQRepository(pool *pgxpool.Pool) dlq.DLQRepository {
	return &dlqRepository{pool: pool}
}

func (r *dlqRepository) Create(ctx context.Context, rec *dlq.DLQRecord) error {
	db := GetQueryer(ctx, r.pool)

	_, err := db.Exec(ctx, `
		INSERT INTO integration.dlq_records (
			dlq_id, connector_id, tenant_id, data_residency_region,
			event_type, payload_json, failure_reason,
			retry_count, status, created_at, updated_at
		) VALUES (
			$1::uuid, $2::uuid, $3::uuid, $4,
			$5, $6::jsonb, $7,
			$8, $9, $10, $11
		)`,
		rec.DLQID, rec.ConnectorID, rec.TenantID, rec.DataResidencyRegion,
		rec.EventType, rec.PayloadJSON, rec.FailureReason,
		rec.RetryCount, rec.Status, rec.CreatedAt, rec.UpdatedAt,
	)
	return err
}

func (r *dlqRepository) GetByID(ctx context.Context, id string) (*dlq.DLQRecord, error) {
	db := GetQueryer(ctx, r.pool)

	row := db.QueryRow(ctx, `
		SELECT
			dlq_id, connector_id, tenant_id, data_residency_region,
			event_type, payload_json, failure_reason,
			retry_count, status, created_at, updated_at
		FROM integration.dlq_records
		WHERE dlq_id = $1::uuid AND tenant_id = $2::uuid
	`, id, GetTenantID(ctx))

	return scanDLQ(row)
}

func (r *dlqRepository) ListPending(ctx context.Context, tenantID string, limit int) ([]dlq.DLQRecord, error) {
	db := GetQueryer(ctx, r.pool)

	rows, err := db.Query(ctx, `
		SELECT
			dlq_id, connector_id, tenant_id, data_residency_region,
			event_type, payload_json, failure_reason,
			retry_count, status, created_at, updated_at
		FROM integration.dlq_records
		WHERE tenant_id = $1::uuid AND status = 'PENDING'
		ORDER BY created_at DESC
		LIMIT $2
	`, tenantID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []dlq.DLQRecord
	for rows.Next() {
		rec, err := scanDLQ(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, *rec)
	}
	return result, rows.Err()
}

func (r *dlqRepository) Update(ctx context.Context, rec *dlq.DLQRecord) error {
	db := GetQueryer(ctx, r.pool)

	tag, err := db.Exec(ctx, `
		UPDATE integration.dlq_records SET
			retry_count = $1,
			status      = $2,
			updated_at  = $3
		WHERE dlq_id = $4::uuid AND tenant_id = $5::uuid
	`, rec.RetryCount, rec.Status, time.Now().UTC(), rec.DLQID, rec.TenantID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errors.New("DLQ record update failed: record not found")
	}
	return nil
}

func scanDLQ(s scanner) (*dlq.DLQRecord, error) {
	rec := &dlq.DLQRecord{}
	err := s.Scan(
		&rec.DLQID, &rec.ConnectorID, &rec.TenantID, &rec.DataResidencyRegion,
		&rec.EventType, &rec.PayloadJSON, &rec.FailureReason,
		&rec.RetryCount, &rec.Status, &rec.CreatedAt, &rec.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return rec, err
}
