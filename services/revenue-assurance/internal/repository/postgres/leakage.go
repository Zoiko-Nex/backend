package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/revenue-assurance/internal/domain/leakage"
)

type leakageCaseRepository struct {
	pool *pgxpool.Pool
}

func NewLeakageCaseRepository(pool *pgxpool.Pool) leakage.LeakageCaseRepository {
	return &leakageCaseRepository{pool: pool}
}

func (r *leakageCaseRepository) Create(ctx context.Context, lc *leakage.LeakageCase) error {
	db := GetQueryer(ctx, r.pool)

	if lc.CreatedAt.IsZero() {
		lc.CreatedAt = time.Now().UTC()
	}
	if lc.UpdatedAt.IsZero() {
		lc.UpdatedAt = time.Now().UTC()
	}
	if lc.DetectedAt.IsZero() {
		lc.DetectedAt = time.Now().UTC()
	}
	if lc.Status == "" {
		lc.Status = leakage.StatusOpen
	}
	if lc.Version == 0 {
		lc.Version = 1
	}
	if lc.DataResidencyRegion == "" {
		lc.DataResidencyRegion = "us-east-1"
	}

	query := `
		INSERT INTO assurance.leakage_cases (
			leakage_case_id, tenant_id, brand_id, country_code, jurisdiction_code,
			data_residency_region, run_id, leakage_type, severity, status,
			source_aggregate_type, source_aggregate_id, description,
			leakage_amount_minor_units, currency_code,
			assigned_to, correlation_id, causation_id, source_system, trace_id, evidence_id,
			version, detected_at, created_at, created_by, updated_at, updated_by
		)
		VALUES (
			COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()),
			$2::uuid, COALESCE(NULLIF($3, '')::uuid, '00000000-0000-0000-0000-000000000000'::uuid), $4, $5,
			$6, $7::uuid, $8, $9, $10,
			$11, NULLIF($12, '')::uuid, $13,
			$14, $15,
			$16, $17, $18, $19, $20, $21,
			$22, $23, $24, $25, $26, $27
		)
		RETURNING leakage_case_id, created_at, updated_at
	`

	err := db.QueryRow(ctx, query,
		lc.ID, lc.TenantID, lc.BrandID, lc.CountryCode, lc.JurisdictionCode,
		lc.DataResidencyRegion, lc.RunID, lc.LeakageType, lc.Severity, lc.Status,
		lc.SourceAggregateType, lc.SourceAggregateID, lc.Description,
		lc.LeakageAmountMinorUnits, nullableText(lc.CurrencyCode),
		lc.AssignedTo, lc.CorrelationID, lc.CausationID, lc.SourceSystem, lc.TraceID, lc.EvidenceID,
		lc.Version, lc.DetectedAt, lc.CreatedAt, lc.CreatedBy, lc.UpdatedAt, lc.UpdatedBy,
	).Scan(&lc.ID, &lc.CreatedAt, &lc.UpdatedAt)

	if err != nil {
		return fmt.Errorf("failed to create leakage case: %w", err)
	}
	return nil
}

func (r *leakageCaseRepository) GetByID(ctx context.Context, tenantID, id string) (*leakage.LeakageCase, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT leakage_case_id, tenant_id, brand_id, country_code, jurisdiction_code,
		       data_residency_region, run_id, leakage_type, severity, status,
		       source_aggregate_type, source_aggregate_id, description,
		       leakage_amount_minor_units, currency_code,
		       resolution_notes, assigned_to,
		       correlation_id, causation_id, source_system, trace_id, evidence_id,
		       version, detected_at, resolved_at,
		       created_at, created_by, updated_at, updated_by, deleted_at, deleted_by
		FROM assurance.leakage_cases
		WHERE leakage_case_id = $1::uuid AND tenant_id = $2::uuid AND deleted_at IS NULL
	`

	var lc leakage.LeakageCase
	var sourceAggType, sourceAggID, currencyCode *string
	var resolutionNotes, assignedTo *string
	var correlationID, causationID, sourceSystem, traceID, evidenceID *string
	var createdBy, updatedBy, deletedBy *string

	err := db.QueryRow(ctx, query, id, tenantID).Scan(
		&lc.ID, &lc.TenantID, &lc.BrandID, &lc.CountryCode, &lc.JurisdictionCode,
		&lc.DataResidencyRegion, &lc.RunID, &lc.LeakageType, &lc.Severity, &lc.Status,
		&sourceAggType, &sourceAggID, &lc.Description,
		&lc.LeakageAmountMinorUnits, &currencyCode,
		&resolutionNotes, &assignedTo,
		&correlationID, &causationID, &sourceSystem, &traceID, &evidenceID,
		&lc.Version, &lc.DetectedAt, &lc.ResolvedAt,
		&lc.CreatedAt, &createdBy, &lc.UpdatedAt, &updatedBy, &lc.DeletedAt, &deletedBy,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get leakage case: %w", err)
	}

	lc.SourceAggregateType = derefString(sourceAggType)
	lc.SourceAggregateID = derefString(sourceAggID)
	lc.CurrencyCode = derefString(currencyCode)
	lc.ResolutionNotes = derefString(resolutionNotes)
	lc.AssignedTo = derefString(assignedTo)
	lc.CorrelationID = derefString(correlationID)
	lc.CausationID = derefString(causationID)
	lc.SourceSystem = derefString(sourceSystem)
	lc.TraceID = derefString(traceID)
	lc.EvidenceID = derefString(evidenceID)
	lc.CreatedBy = derefString(createdBy)
	lc.UpdatedBy = derefString(updatedBy)
	lc.DeletedBy = derefString(deletedBy)

	return &lc, nil
}

func (r *leakageCaseRepository) Update(ctx context.Context, lc *leakage.LeakageCase) error {
	db := GetQueryer(ctx, r.pool)

	currentVersion := lc.Version
	newVersion := currentVersion + 1
	updatedAt := time.Now().UTC()

	query := `
		UPDATE assurance.leakage_cases
		SET status = $1, severity = $2, resolution_notes = $3, assigned_to = $4,
		    resolved_at = $5, version = $6, updated_at = $7, updated_by = $8
		WHERE leakage_case_id = $9::uuid AND tenant_id = $10::uuid AND version = $11
		      AND deleted_at IS NULL
	`

	cmd, err := db.Exec(ctx, query,
		lc.Status, lc.Severity, nullableText(lc.ResolutionNotes), nullableText(lc.AssignedTo),
		lc.ResolvedAt, newVersion, updatedAt, lc.UpdatedBy,
		lc.ID, lc.TenantID, currentVersion,
	)
	if err != nil {
		return fmt.Errorf("failed to update leakage case: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return ErrConcurrencyConflict
	}

	lc.Version = newVersion
	lc.UpdatedAt = updatedAt
	return nil
}

func (r *leakageCaseRepository) ListByTenant(ctx context.Context, tenantID, status, leakageType, severity string, limit int, cursor string) ([]leakage.LeakageCase, string, error) {
	db := GetQueryer(ctx, r.pool)

	if limit <= 0 || limit > 100 {
		limit = 50
	}

	query := `
		SELECT leakage_case_id, tenant_id, brand_id, run_id,
		       leakage_type, severity, status, description,
		       leakage_amount_minor_units, currency_code,
		       assigned_to, detected_at, created_at, version
		FROM assurance.leakage_cases
		WHERE tenant_id = $1::uuid AND deleted_at IS NULL
	`
	args := []any{tenantID}
	argIdx := 2

	if status != "" {
		query += fmt.Sprintf(" AND status = $%d", argIdx)
		args = append(args, status)
		argIdx++
	}
	if leakageType != "" {
		query += fmt.Sprintf(" AND leakage_type = $%d", argIdx)
		args = append(args, leakageType)
		argIdx++
	}
	if severity != "" {
		query += fmt.Sprintf(" AND severity = $%d", argIdx)
		args = append(args, severity)
		argIdx++
	}
	if cursor != "" {
		query += fmt.Sprintf(" AND leakage_case_id > $%d::uuid", argIdx)
		args = append(args, cursor)
		argIdx++
	}

	query += fmt.Sprintf(" ORDER BY detected_at DESC LIMIT $%d", argIdx)
	args = append(args, limit+1)

	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return nil, "", fmt.Errorf("failed to list leakage cases: %w", err)
	}
	defer rows.Close()

	var cases []leakage.LeakageCase
	for rows.Next() {
		var lc leakage.LeakageCase
		var assignedTo, currencyCode *string
		err := rows.Scan(
			&lc.ID, &lc.TenantID, &lc.BrandID, &lc.RunID,
			&lc.LeakageType, &lc.Severity, &lc.Status, &lc.Description,
			&lc.LeakageAmountMinorUnits, &currencyCode,
			&assignedTo, &lc.DetectedAt, &lc.CreatedAt, &lc.Version,
		)
		if err != nil {
			return nil, "", fmt.Errorf("failed to scan leakage case: %w", err)
		}
		lc.CurrencyCode = derefString(currencyCode)
		lc.AssignedTo = derefString(assignedTo)
		cases = append(cases, lc)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}

	var nextCursor string
	if len(cases) > limit {
		nextCursor = cases[limit-1].ID
		cases = cases[:limit]
	}

	return cases, nextCursor, nil
}

func (r *leakageCaseRepository) ListByRun(ctx context.Context, tenantID, runID string, limit int) ([]leakage.LeakageCase, error) {
	db := GetQueryer(ctx, r.pool)
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	query := `
		SELECT leakage_case_id, tenant_id, brand_id, run_id,
		       leakage_type, severity, status, description,
		       leakage_amount_minor_units, currency_code,
		       detected_at, created_at, version
		FROM assurance.leakage_cases
		WHERE run_id = $1::uuid AND tenant_id = $2::uuid AND deleted_at IS NULL
		ORDER BY detected_at DESC
		LIMIT $3
	`

	rows, err := db.Query(ctx, query, runID, tenantID, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to list leakage cases by run: %w", err)
	}
	defer rows.Close()

	var cases []leakage.LeakageCase
	for rows.Next() {
		var lc leakage.LeakageCase
		var currencyCode *string
		err := rows.Scan(
			&lc.ID, &lc.TenantID, &lc.BrandID, &lc.RunID,
			&lc.LeakageType, &lc.Severity, &lc.Status, &lc.Description,
			&lc.LeakageAmountMinorUnits, &currencyCode,
			&lc.DetectedAt, &lc.CreatedAt, &lc.Version,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan leakage case: %w", err)
		}
		lc.CurrencyCode = derefString(currencyCode)
		cases = append(cases, lc)
	}
	return cases, rows.Err()
}

func (r *leakageCaseRepository) CountBySeverity(ctx context.Context, tenantID string) (map[string]int, error) {
	db := GetQueryer(ctx, r.pool)
	query := `SELECT severity, COUNT(*) FROM assurance.leakage_cases WHERE tenant_id = $1::uuid AND deleted_at IS NULL GROUP BY severity`
	rows, err := db.Query(ctx, query, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	counts := make(map[string]int)
	for rows.Next() {
		var sev string
		var cnt int
		if err := rows.Scan(&sev, &cnt); err != nil {
			return nil, err
		}
		counts[sev] = cnt
	}
	return counts, rows.Err()
}

func (r *leakageCaseRepository) CountByStatus(ctx context.Context, tenantID string) (map[string]int, error) {
	db := GetQueryer(ctx, r.pool)
	query := `SELECT status, COUNT(*) FROM assurance.leakage_cases WHERE tenant_id = $1::uuid AND deleted_at IS NULL GROUP BY status`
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

func (r *leakageCaseRepository) SumLeakageByType(ctx context.Context, tenantID, currencyCode string) (map[string]int64, error) {
	db := GetQueryer(ctx, r.pool)
	query := `
		SELECT leakage_type, COALESCE(SUM(leakage_amount_minor_units), 0) as total
		FROM assurance.leakage_cases
		WHERE tenant_id = $1::uuid AND currency_code = $2 AND deleted_at IS NULL
		      AND status NOT IN ('FALSE_POSITIVE')
		GROUP BY leakage_type
	`
	rows, err := db.Query(ctx, query, tenantID, currencyCode)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	sums := make(map[string]int64)
	for rows.Next() {
		var leakageType string
		var total int64
		if err := rows.Scan(&leakageType, &total); err != nil {
			return nil, err
		}
		sums[leakageType] = total
	}
	return sums, rows.Err()
}
