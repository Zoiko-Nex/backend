package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/usage-ingestion-mediation/internal/domain/suspense"
)

type suspenseRepository struct{ pool *pgxpool.Pool }

func NewSuspenseRepository(pool *pgxpool.Pool) suspense.Repository {
	return &suspenseRepository{pool: pool}
}

func (r *suspenseRepository) Create(ctx context.Context, s *suspense.SuspenseEntry) error {
	db := GetQueryer(ctx, r.pool)
	now := time.Now().UTC()
	s.CreatedAt = now
	s.UpdatedAt = now

	return db.QueryRow(ctx, `
		INSERT INTO usage.suspense_queue (
			raw_record_id, tenant_id, failure_reason, failure_code,
			status, correlation_id, created_at, updated_at
		) VALUES ($1::uuid, $2::uuid, $3, $4, $5, NULLIF($6,''), $7, $8)
		RETURNING suspense_id`,
		s.RawRecordID, s.TenantID, s.FailureReason, s.FailureCode,
		s.Status, s.CorrelationID, now, now,
	).Scan(&s.ID)
}

func (r *suspenseRepository) GetByID(ctx context.Context, tenantID, id string) (*suspense.SuspenseEntry, error) {
	db := GetQueryer(ctx, r.pool)
	s := &suspense.SuspenseEntry{}
	var assignedTo, resolutionNotes, correlationID *string

	err := db.QueryRow(ctx, `
		SELECT suspense_id, raw_record_id, tenant_id,
		       failure_reason, failure_code, status,
		       assigned_to, resolution_notes, correlation_id,
		       created_at, updated_at
		FROM usage.suspense_queue
		WHERE suspense_id = $1::uuid AND tenant_id = $2::uuid`, id, tenantID,
	).Scan(
		&s.ID, &s.RawRecordID, &s.TenantID,
		&s.FailureReason, &s.FailureCode, &s.Status,
		&assignedTo, &resolutionNotes, &correlationID,
		&s.CreatedAt, &s.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	deref(assignedTo, &s.AssignedTo)
	deref(resolutionNotes, &s.ResolutionNotes)
	deref(correlationID, &s.CorrelationID)
	return s, nil
}

func (r *suspenseRepository) Update(ctx context.Context, s *suspense.SuspenseEntry) error {
	db := GetQueryer(ctx, r.pool)
	s.UpdatedAt = time.Now().UTC()
	tag, err := db.Exec(ctx, `
		UPDATE usage.suspense_queue
		SET status = $1, assigned_to = NULLIF($2,''), resolution_notes = NULLIF($3,''), updated_at = $4
		WHERE suspense_id = $5::uuid AND tenant_id = $6::uuid`,
		s.Status, s.AssignedTo, s.ResolutionNotes, s.UpdatedAt,
		s.ID, s.TenantID,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return suspense.ErrNotFound
	}
	return nil
}

func (r *suspenseRepository) List(ctx context.Context, tenantID, status string, limit, offset int) ([]suspense.SuspenseEntry, error) {
	db := GetQueryer(ctx, r.pool)
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	query := `SELECT suspense_id, raw_record_id, tenant_id,
	                 failure_reason, failure_code, status,
	                 assigned_to, created_at, updated_at
	          FROM usage.suspense_queue WHERE tenant_id = $1::uuid`
	args := []any{tenantID}
	n := 2
	if status != "" {
		query += fmt.Sprintf(` AND status = $%d`, n)
		args = append(args, status)
		n++
	}
	query += fmt.Sprintf(` ORDER BY created_at DESC LIMIT $%d OFFSET $%d`, n, n+1)
	args = append(args, limit, offset)

	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []suspense.SuspenseEntry
	for rows.Next() {
		var s suspense.SuspenseEntry
		var assignedTo *string
		if err := rows.Scan(
			&s.ID, &s.RawRecordID, &s.TenantID,
			&s.FailureReason, &s.FailureCode, &s.Status,
			&assignedTo, &s.CreatedAt, &s.UpdatedAt,
		); err != nil {
			return nil, err
		}
		deref(assignedTo, &s.AssignedTo)
		out = append(out, s)
	}
	return out, rows.Err()
}

func (r *suspenseRepository) GetByRawRecordID(ctx context.Context, tenantID, rawRecordID string) (*suspense.SuspenseEntry, error) {
	db := GetQueryer(ctx, r.pool)
	s := &suspense.SuspenseEntry{}
	var assignedTo, resolutionNotes, correlationID *string

	err := db.QueryRow(ctx, `
		SELECT suspense_id, raw_record_id, tenant_id,
		       failure_reason, failure_code, status,
		       assigned_to, resolution_notes, correlation_id,
		       created_at, updated_at
		FROM usage.suspense_queue
		WHERE raw_record_id = $1::uuid AND tenant_id = $2::uuid
		ORDER BY created_at DESC LIMIT 1`, rawRecordID, tenantID,
	).Scan(
		&s.ID, &s.RawRecordID, &s.TenantID,
		&s.FailureReason, &s.FailureCode, &s.Status,
		&assignedTo, &resolutionNotes, &correlationID,
		&s.CreatedAt, &s.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	deref(assignedTo, &s.AssignedTo)
	deref(resolutionNotes, &s.ResolutionNotes)
	deref(correlationID, &s.CorrelationID)
	return s, nil
}
