package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/revenue-assurance/internal/domain/reconciliation"
)

var ErrConcurrencyConflict = errors.New("concurrency conflict: entity version mismatch")

type reconciliationRunRepository struct {
	pool *pgxpool.Pool
}

func NewReconciliationRunRepository(pool *pgxpool.Pool) reconciliation.ReconciliationRunRepository {
	return &reconciliationRunRepository{pool: pool}
}

func (r *reconciliationRunRepository) Create(ctx context.Context, run *reconciliation.ReconciliationRun) error {
	db := GetQueryer(ctx, r.pool)

	if run.CreatedAt.IsZero() {
		run.CreatedAt = time.Now().UTC()
	}
	if run.UpdatedAt.IsZero() {
		run.UpdatedAt = time.Now().UTC()
	}
	if run.StartedAt.IsZero() {
		run.StartedAt = time.Now().UTC()
	}
	if run.Status == "" {
		run.Status = reconciliation.StatusRunning
	}
	if run.Version == 0 {
		run.Version = 1
	}
	if run.DataResidencyRegion == "" {
		run.DataResidencyRegion = "us-east-1"
	}

	query := `
		INSERT INTO assurance.reconciliation_runs (
			run_id, tenant_id, brand_id, country_code, jurisdiction_code,
			data_residency_region, run_type, status,
			period_start, period_end,
			records_checked, records_matched, records_mismatched, records_missing,
			leakage_cases_opened, summary_notes, error_details,
			correlation_id, causation_id, source_system, trace_id, evidence_id,
			version, started_at, created_at, created_by, updated_at, updated_by
		)
		VALUES (
			COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()),
			$2::uuid, COALESCE(NULLIF($3, '')::uuid, '00000000-0000-0000-0000-000000000000'::uuid), $4, $5,
			$6, $7, $8,
			$9, $10,
			$11, $12, $13, $14,
			$15, $16, $17,
			$18, $19, $20, $21, $22,
			$23, $24, $25, $26, $27, $28
		)
		RETURNING run_id, created_at, updated_at
	`

	err := db.QueryRow(ctx, query,
		run.ID, run.TenantID, run.BrandID, run.CountryCode, run.JurisdictionCode,
		run.DataResidencyRegion, run.RunType, run.Status,
		run.PeriodStart, run.PeriodEnd,
		run.RecordsChecked, run.RecordsMatched, run.RecordsMismatched, run.RecordsMissing,
		run.LeakageCasesOpened, nullableText(run.SummaryNotes), nullableText(run.ErrorDetails),
		run.CorrelationID, run.CausationID, run.SourceSystem, run.TraceID, run.EvidenceID,
		run.Version, run.StartedAt, run.CreatedAt, run.CreatedBy, run.UpdatedAt, run.UpdatedBy,
	).Scan(&run.ID, &run.CreatedAt, &run.UpdatedAt)

	if err != nil {
		return fmt.Errorf("failed to create reconciliation run: %w", err)
	}
	return nil
}

func (r *reconciliationRunRepository) GetByID(ctx context.Context, tenantID, id string) (*reconciliation.ReconciliationRun, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT run_id, tenant_id, brand_id, country_code, jurisdiction_code,
		       data_residency_region, run_type, status,
		       period_start, period_end,
		       records_checked, records_matched, records_mismatched, records_missing,
		       leakage_cases_opened, summary_notes, error_details,
		       correlation_id, causation_id, source_system, trace_id, evidence_id,
		       version, started_at, completed_at,
		       created_at, created_by, updated_at, updated_by, deleted_at, deleted_by
		FROM assurance.reconciliation_runs
		WHERE run_id = $1::uuid AND tenant_id = $2::uuid AND deleted_at IS NULL
	`

	var run reconciliation.ReconciliationRun
	var summaryNotes, errorDetails *string
	var correlationID, causationID, sourceSystem, traceID, evidenceID *string
	var createdBy, updatedBy, deletedBy *string

	err := db.QueryRow(ctx, query, id, tenantID).Scan(
		&run.ID, &run.TenantID, &run.BrandID, &run.CountryCode, &run.JurisdictionCode,
		&run.DataResidencyRegion, &run.RunType, &run.Status,
		&run.PeriodStart, &run.PeriodEnd,
		&run.RecordsChecked, &run.RecordsMatched, &run.RecordsMismatched, &run.RecordsMissing,
		&run.LeakageCasesOpened, &summaryNotes, &errorDetails,
		&correlationID, &causationID, &sourceSystem, &traceID, &evidenceID,
		&run.Version, &run.StartedAt, &run.CompletedAt,
		&run.CreatedAt, &createdBy, &run.UpdatedAt, &updatedBy, &run.DeletedAt, &deletedBy,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get reconciliation run: %w", err)
	}

	run.SummaryNotes = derefString(summaryNotes)
	run.ErrorDetails = derefString(errorDetails)
	run.CorrelationID = derefString(correlationID)
	run.CausationID = derefString(causationID)
	run.SourceSystem = derefString(sourceSystem)
	run.TraceID = derefString(traceID)
	run.EvidenceID = derefString(evidenceID)
	run.CreatedBy = derefString(createdBy)
	run.UpdatedBy = derefString(updatedBy)
	run.DeletedBy = derefString(deletedBy)

	return &run, nil
}

func (r *reconciliationRunRepository) Update(ctx context.Context, run *reconciliation.ReconciliationRun) error {
	db := GetQueryer(ctx, r.pool)

	currentVersion := run.Version
	newVersion := currentVersion + 1
	updatedAt := time.Now().UTC()

	query := `
		UPDATE assurance.reconciliation_runs
		SET status = $1, records_checked = $2, records_matched = $3,
		    records_mismatched = $4, records_missing = $5,
		    leakage_cases_opened = $6, summary_notes = $7, error_details = $8,
		    completed_at = $9, version = $10, updated_at = $11, updated_by = $12
		WHERE run_id = $13::uuid AND tenant_id = $14::uuid AND version = $15
		      AND deleted_at IS NULL
	`

	cmd, err := db.Exec(ctx, query,
		run.Status, run.RecordsChecked, run.RecordsMatched,
		run.RecordsMismatched, run.RecordsMissing,
		run.LeakageCasesOpened, nullableText(run.SummaryNotes), nullableText(run.ErrorDetails),
		run.CompletedAt, newVersion, updatedAt, run.UpdatedBy,
		run.ID, run.TenantID, currentVersion,
	)
	if err != nil {
		return fmt.Errorf("failed to update reconciliation run: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return ErrConcurrencyConflict
	}

	run.Version = newVersion
	run.UpdatedAt = updatedAt
	return nil
}

func (r *reconciliationRunRepository) ListByTenant(ctx context.Context, tenantID, status, runType string, limit int, cursor string) ([]reconciliation.ReconciliationRun, string, error) {
	db := GetQueryer(ctx, r.pool)

	if limit <= 0 || limit > 100 {
		limit = 50
	}

	query := `
		SELECT run_id, tenant_id, brand_id, run_type, status,
		       period_start, period_end,
		       records_checked, records_matched, records_mismatched, records_missing,
		       leakage_cases_opened, started_at, completed_at, created_at, version
		FROM assurance.reconciliation_runs
		WHERE tenant_id = $1::uuid AND deleted_at IS NULL
	`
	args := []any{tenantID}
	argIdx := 2

	if status != "" {
		query += fmt.Sprintf(" AND status = $%d", argIdx)
		args = append(args, status)
		argIdx++
	}
	if runType != "" {
		query += fmt.Sprintf(" AND run_type = $%d", argIdx)
		args = append(args, runType)
		argIdx++
	}
	if cursor != "" {
		query += fmt.Sprintf(" AND run_id > $%d::uuid", argIdx)
		args = append(args, cursor)
		argIdx++
	}

	query += fmt.Sprintf(" ORDER BY started_at DESC LIMIT $%d", argIdx)
	args = append(args, limit+1)

	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return nil, "", fmt.Errorf("failed to list reconciliation runs: %w", err)
	}
	defer rows.Close()

	var runs []reconciliation.ReconciliationRun
	for rows.Next() {
		var run reconciliation.ReconciliationRun
		err := rows.Scan(
			&run.ID, &run.TenantID, &run.BrandID, &run.RunType, &run.Status,
			&run.PeriodStart, &run.PeriodEnd,
			&run.RecordsChecked, &run.RecordsMatched, &run.RecordsMismatched, &run.RecordsMissing,
			&run.LeakageCasesOpened, &run.StartedAt, &run.CompletedAt, &run.CreatedAt, &run.Version,
		)
		if err != nil {
			return nil, "", fmt.Errorf("failed to scan reconciliation run: %w", err)
		}
		runs = append(runs, run)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}

	var nextCursor string
	if len(runs) > limit {
		nextCursor = runs[limit-1].ID
		runs = runs[:limit]
	}

	return runs, nextCursor, nil
}

func (r *reconciliationRunRepository) CountByStatus(ctx context.Context, tenantID string) (map[string]int, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT status, COUNT(*) as cnt
		FROM assurance.reconciliation_runs
		WHERE tenant_id = $1::uuid AND deleted_at IS NULL
		GROUP BY status
	`

	rows, err := db.Query(ctx, query, tenantID)
	if err != nil {
		return nil, fmt.Errorf("failed to count runs by status: %w", err)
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

// ─── Helpers ────────────────────────────────────────────────────────────────

func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func nullableText(s string) any {
	if s == "" {
		return nil
	}
	return s
}
