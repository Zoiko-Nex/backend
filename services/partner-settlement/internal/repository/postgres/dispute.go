package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/partner-settlement/internal/domain/dispute"
)

type disputeRepository struct {
	pool *pgxpool.Pool
}

func NewSettlementDisputeRepository(pool *pgxpool.Pool) dispute.SettlementDisputeRepository {
	return &disputeRepository{pool: pool}
}

func (r *disputeRepository) Create(ctx context.Context, d *dispute.SettlementDispute) error {
	db := GetQueryer(ctx, r.pool)

	if d.CreatedAt.IsZero() {
		d.CreatedAt = time.Now().UTC()
	}
	if d.UpdatedAt.IsZero() {
		d.UpdatedAt = time.Now().UTC()
	}
	if d.OpenedAt.IsZero() {
		d.OpenedAt = time.Now().UTC()
	}
	if d.Version == 0 {
		d.Version = 1
	}
	if d.DataResidencyRegion == "" {
		d.DataResidencyRegion = "us-east-1"
	}

	query := `
		INSERT INTO settlement.settlement_disputes (
			dispute_id, tenant_id, brand_id, data_residency_region,
			run_id, partner_id, status, reason,
			resolution_notes, assigned_to,
			adjustment_amount_minor_units, currency_code,
			correlation_id, evidence_id,
			version, opened_at, created_at, created_by, updated_at, updated_by
		)
		VALUES (
			COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()),
			$2::uuid, $3::uuid, $4,
			$5::uuid, $6::uuid, $7, $8,
			$9, $10,
			$11, $12,
			$13, $14,
			$15, $16, $17, $18, $19, $20
		)
		RETURNING dispute_id, created_at, updated_at
	`

	err := db.QueryRow(ctx, query,
		d.ID, d.TenantID, d.BrandID, d.DataResidencyRegion,
		d.RunID, d.PartnerID, d.Status, d.Reason,
		nullableText(d.ResolutionNotes), nullableText(d.AssignedTo),
		d.AdjustmentAmountMinorUnits, nullableText(d.CurrencyCode),
		d.CorrelationID, d.EvidenceID,
		d.Version, d.OpenedAt, d.CreatedAt, d.CreatedBy, d.UpdatedAt, d.UpdatedBy,
	).Scan(&d.ID, &d.CreatedAt, &d.UpdatedAt)

	if err != nil {
		return fmt.Errorf("failed to create settlement dispute: %w", err)
	}
	return nil
}

func (r *disputeRepository) GetByID(ctx context.Context, tenantID, id string) (*dispute.SettlementDispute, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT dispute_id, tenant_id, brand_id, data_residency_region,
		       run_id, partner_id, status, reason,
		       resolution_notes, assigned_to,
		       adjustment_amount_minor_units, currency_code,
		       correlation_id, evidence_id,
		       version, opened_at, resolved_at,
		       created_at, created_by, updated_at, updated_by, deleted_at, deleted_by
		FROM settlement.settlement_disputes
		WHERE dispute_id = $1::uuid AND tenant_id = $2::uuid AND deleted_at IS NULL
	`

	var d dispute.SettlementDispute
	var resolutionNotes, assignedTo, currencyCode *string
	var correlationID, evidenceID *string
	var createdBy, updatedBy, deletedBy *string

	err := db.QueryRow(ctx, query, id, tenantID).Scan(
		&d.ID, &d.TenantID, &d.BrandID, &d.DataResidencyRegion,
		&d.RunID, &d.PartnerID, &d.Status, &d.Reason,
		&resolutionNotes, &assignedTo,
		&d.AdjustmentAmountMinorUnits, &currencyCode,
		&correlationID, &evidenceID,
		&d.Version, &d.OpenedAt, &d.ResolvedAt,
		&d.CreatedAt, &createdBy, &d.UpdatedAt, &updatedBy, &d.DeletedAt, &deletedBy,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get settlement dispute: %w", err)
	}

	d.ResolutionNotes = derefString(resolutionNotes)
	d.AssignedTo = derefString(assignedTo)
	d.CurrencyCode = derefString(currencyCode)
	d.CorrelationID = derefString(correlationID)
	d.EvidenceID = derefString(evidenceID)
	d.CreatedBy = derefString(createdBy)
	d.UpdatedBy = derefString(updatedBy)

	return &d, nil
}

func (r *disputeRepository) Update(ctx context.Context, d *dispute.SettlementDispute) error {
	db := GetQueryer(ctx, r.pool)
	currentVersion := d.Version
	newVersion := currentVersion + 1
	updatedAt := time.Now().UTC()

	query := `
		UPDATE settlement.settlement_disputes
		SET status = $1, resolution_notes = $2, assigned_to = $3,
		    adjustment_amount_minor_units = $4, currency_code = $5,
		    resolved_at = $6, version = $7, updated_at = $8, updated_by = $9
		WHERE dispute_id = $10::uuid AND tenant_id = $11::uuid AND version = $12
		      AND deleted_at IS NULL
	`

	cmd, err := db.Exec(ctx, query,
		d.Status, nullableText(d.ResolutionNotes), nullableText(d.AssignedTo),
		d.AdjustmentAmountMinorUnits, nullableText(d.CurrencyCode),
		d.ResolvedAt, newVersion, updatedAt, d.UpdatedBy,
		d.ID, d.TenantID, currentVersion,
	)
	if err != nil {
		return fmt.Errorf("failed to update settlement dispute: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return ErrConcurrencyConflict
	}
	d.Version = newVersion
	d.UpdatedAt = updatedAt
	return nil
}

func (r *disputeRepository) ListByTenant(ctx context.Context, tenantID, status string, limit int, cursor string) ([]dispute.SettlementDispute, string, error) {
	db := GetQueryer(ctx, r.pool)
	if limit <= 0 || limit > 100 {
		limit = 50
	}

	query := `SELECT dispute_id, tenant_id, brand_id, run_id, partner_id, status,
	                 reason, opened_at, created_at, version
	          FROM settlement.settlement_disputes
	          WHERE tenant_id = $1::uuid AND deleted_at IS NULL`
	args := []any{tenantID}
	argIdx := 2

	if status != "" {
		query += fmt.Sprintf(" AND status = $%d", argIdx)
		args = append(args, status)
		argIdx++
	}
	if cursor != "" {
		query += fmt.Sprintf(" AND dispute_id > $%d::uuid", argIdx)
		args = append(args, cursor)
		argIdx++
	}
	query += fmt.Sprintf(" ORDER BY opened_at DESC LIMIT $%d", argIdx)
	args = append(args, limit+1)

	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()

	var disputes []dispute.SettlementDispute
	for rows.Next() {
		var d dispute.SettlementDispute
		err := rows.Scan(&d.ID, &d.TenantID, &d.BrandID, &d.RunID, &d.PartnerID, &d.Status,
			&d.Reason, &d.OpenedAt, &d.CreatedAt, &d.Version)
		if err != nil {
			return nil, "", err
		}
		disputes = append(disputes, d)
	}

	var nextCursor string
	if len(disputes) > limit {
		nextCursor = disputes[limit-1].ID
		disputes = disputes[:limit]
	}
	return disputes, nextCursor, rows.Err()
}

func (r *disputeRepository) ListByRun(ctx context.Context, tenantID, runID string, limit int) ([]dispute.SettlementDispute, error) {
	db := GetQueryer(ctx, r.pool)
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	query := `SELECT dispute_id, tenant_id, brand_id, run_id, partner_id, status,
	                 reason, opened_at, created_at, version
	          FROM settlement.settlement_disputes
	          WHERE run_id = $1::uuid AND tenant_id = $2::uuid AND deleted_at IS NULL
	          ORDER BY opened_at DESC LIMIT $3`

	rows, err := db.Query(ctx, query, runID, tenantID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var disputes []dispute.SettlementDispute
	for rows.Next() {
		var d dispute.SettlementDispute
		err := rows.Scan(&d.ID, &d.TenantID, &d.BrandID, &d.RunID, &d.PartnerID, &d.Status,
			&d.Reason, &d.OpenedAt, &d.CreatedAt, &d.Version)
		if err != nil {
			return nil, err
		}
		disputes = append(disputes, d)
	}
	return disputes, rows.Err()
}

func (r *disputeRepository) CountByStatus(ctx context.Context, tenantID string) (map[string]int, error) {
	db := GetQueryer(ctx, r.pool)
	query := `SELECT status, COUNT(*) FROM settlement.settlement_disputes WHERE tenant_id = $1::uuid AND deleted_at IS NULL GROUP BY status`
	rows, err := db.Query(ctx, query, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	counts := make(map[string]int)
	for rows.Next() {
		var status string
		var cnt int
		if err := rows.Scan(&status, &cnt); err != nil {
			return nil, err
		}
		counts[status] = cnt
	}
	return counts, rows.Err()
}
