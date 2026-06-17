package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/partner-settlement/internal/domain/settlementrun"
)

type settlementRunRepository struct {
	pool *pgxpool.Pool
}

func NewSettlementRunRepository(pool *pgxpool.Pool) settlementrun.SettlementRunRepository {
	return &settlementRunRepository{pool: pool}
}

func (r *settlementRunRepository) Create(ctx context.Context, run *settlementrun.SettlementRun) error {
	db := GetQueryer(ctx, r.pool)

	if run.CreatedAt.IsZero() {
		run.CreatedAt = time.Now().UTC()
	}
	if run.UpdatedAt.IsZero() {
		run.UpdatedAt = time.Now().UTC()
	}
	if run.Version == 0 {
		run.Version = 1
	}
	if run.DataResidencyRegion == "" {
		run.DataResidencyRegion = "us-east-1"
	}
	if run.SettlementCurrency == "" {
		run.SettlementCurrency = run.CurrencyCode
	}

	query := `
		INSERT INTO settlement.settlement_runs (
			run_id, tenant_id, brand_id, country_code, jurisdiction_code,
			data_residency_region, partner_id, partner_name, status,
			period_start, period_end,
			total_cost_minor_units, total_revenue_minor_units, net_settlement_minor_units,
			currency_code, settlement_currency, cost_line_count, statement_ref, notes, dispute_reason,
			fx_rate_id, fx_rate_source, fx_rate_snapshot,
			policy_version_id, approved_by,
			correlation_id, causation_id, source_system, trace_id, evidence_id,
			version, closed_at, statement_generated_at, approved_at, payment_initiated_at,
			created_at, created_by, updated_at, updated_by
		)
		VALUES (
			COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()),
			$2::uuid, $3::uuid, $4, $5,
			$6, $7::uuid, $8, $9,
			$10, $11,
			$12, $13, $14,
			$15, $16, $17, $18, $19, $20,
			$21, $22, $23,
			$24, $25,
			$26, $27, $28, $29, $30,
			$31, $32, $33, $34, $35,
			$36, $37, $38, $39
		)
		RETURNING run_id, created_at, updated_at
	`

	err := db.QueryRow(ctx, query,
		run.ID, run.TenantID, run.BrandID, run.CountryCode, run.JurisdictionCode,
		run.DataResidencyRegion, run.PartnerID, run.PartnerName, run.Status,
		run.PeriodStart, run.PeriodEnd,
		run.TotalCostMinorUnits, run.TotalRevenueMinorUnits, run.NetSettlementMinorUnits,
		run.CurrencyCode, run.SettlementCurrency, run.CostLineCount, nullableText(run.StatementRef), nullableText(run.Notes), nullableText(run.DisputeReason),
		nullableText(run.FxRateID), nullableText(run.FxRateSource), nullableText(run.FxRateSnapshot),
		nullableText(run.PolicyVersionID), nullableText(run.ApprovedBy),
		run.CorrelationID, run.CausationID, run.SourceSystem, run.TraceID, run.EvidenceID,
		run.Version, run.ClosedAt, run.StatementGeneratedAt, run.ApprovedAt, run.PaymentInitiatedAt,
		run.CreatedAt, run.CreatedBy, run.UpdatedAt, run.UpdatedBy,
	).Scan(&run.ID, &run.CreatedAt, &run.UpdatedAt)

	if err != nil {
		return fmt.Errorf("failed to create settlement run: %w", err)
	}
	return nil
}

func (r *settlementRunRepository) GetByID(ctx context.Context, tenantID, id string) (*settlementrun.SettlementRun, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT run_id, tenant_id, brand_id, country_code, jurisdiction_code,
		       data_residency_region, partner_id, partner_name, status,
		       period_start, period_end,
		       total_cost_minor_units, total_revenue_minor_units, net_settlement_minor_units,
		       currency_code, settlement_currency, cost_line_count, statement_ref, notes, dispute_reason,
		       fx_rate_id, fx_rate_source, fx_rate_snapshot,
		       policy_version_id, approved_by,
		       correlation_id, causation_id, source_system, trace_id, evidence_id,
		       version, closed_at, statement_generated_at, approved_at, payment_initiated_at,
		       created_at, created_by, updated_at, updated_by, deleted_at, deleted_by
		FROM settlement.settlement_runs
		WHERE run_id = $1::uuid AND tenant_id = $2::uuid AND deleted_at IS NULL
	`

	var sr settlementrun.SettlementRun
	var statementRef, notes, disputeReason *string
	var fxRateID, fxRateSource, fxRateSnapshot *string
	var policyVersionID, approvedBy *string
	var correlationID, causationID, sourceSystem, traceID, evidenceID *string
	var createdBy, updatedBy, deletedBy *string
	var settlementCurrency *string

	err := db.QueryRow(ctx, query, id, tenantID).Scan(
		&sr.ID, &sr.TenantID, &sr.BrandID, &sr.CountryCode, &sr.JurisdictionCode,
		&sr.DataResidencyRegion, &sr.PartnerID, &sr.PartnerName, &sr.Status,
		&sr.PeriodStart, &sr.PeriodEnd,
		&sr.TotalCostMinorUnits, &sr.TotalRevenueMinorUnits, &sr.NetSettlementMinorUnits,
		&sr.CurrencyCode, &settlementCurrency, &sr.CostLineCount, &statementRef, &notes, &disputeReason,
		&fxRateID, &fxRateSource, &fxRateSnapshot,
		&policyVersionID, &approvedBy,
		&correlationID, &causationID, &sourceSystem, &traceID, &evidenceID,
		&sr.Version, &sr.ClosedAt, &sr.StatementGeneratedAt, &sr.ApprovedAt, &sr.PaymentInitiatedAt,
		&sr.CreatedAt, &createdBy, &sr.UpdatedAt, &updatedBy, &sr.DeletedAt, &deletedBy,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get settlement run: %w", err)
	}

	sr.StatementRef = derefString(statementRef)
	sr.Notes = derefString(notes)
	sr.DisputeReason = derefString(disputeReason)
	sr.FxRateID = derefString(fxRateID)
	sr.FxRateSource = derefString(fxRateSource)
	sr.FxRateSnapshot = derefString(fxRateSnapshot)
	sr.PolicyVersionID = derefString(policyVersionID)
	sr.ApprovedBy = derefString(approvedBy)
	sr.CorrelationID = derefString(correlationID)
	sr.CausationID = derefString(causationID)
	sr.SourceSystem = derefString(sourceSystem)
	sr.TraceID = derefString(traceID)
	sr.EvidenceID = derefString(evidenceID)
	sr.CreatedBy = derefString(createdBy)
	sr.UpdatedBy = derefString(updatedBy)
	if settlementCurrency != nil {
		sr.SettlementCurrency = *settlementCurrency
	} else {
		sr.SettlementCurrency = sr.CurrencyCode
	}

	return &sr, nil
}

func (r *settlementRunRepository) Update(ctx context.Context, run *settlementrun.SettlementRun) error {
	db := GetQueryer(ctx, r.pool)
	currentVersion := run.Version
	newVersion := currentVersion + 1
	updatedAt := time.Now().UTC()

	query := `
		UPDATE settlement.settlement_runs
		SET status = $1,
		    total_cost_minor_units = $2, total_revenue_minor_units = $3,
		    net_settlement_minor_units = $4, cost_line_count = $5,
		    statement_ref = $6, notes = $7, dispute_reason = $8,
		    fx_rate_id = $9, fx_rate_source = $10, fx_rate_snapshot = $11,
		    approved_by = $12,
		    closed_at = $13, statement_generated_at = $14, approved_at = $15,
		    payment_initiated_at = $16,
		    version = $17, updated_at = $18, updated_by = $19
		WHERE run_id = $20::uuid AND tenant_id = $21::uuid AND version = $22
		      AND deleted_at IS NULL
	`

	cmd, err := db.Exec(ctx, query,
		run.Status,
		run.TotalCostMinorUnits, run.TotalRevenueMinorUnits,
		run.NetSettlementMinorUnits, run.CostLineCount,
		nullableText(run.StatementRef), nullableText(run.Notes), nullableText(run.DisputeReason),
		nullableText(run.FxRateID), nullableText(run.FxRateSource), nullableText(run.FxRateSnapshot),
		nullableText(run.ApprovedBy),
		run.ClosedAt, run.StatementGeneratedAt, run.ApprovedAt, run.PaymentInitiatedAt,
		newVersion, updatedAt, run.UpdatedBy,
		run.ID, run.TenantID, currentVersion,
	)
	if err != nil {
		return fmt.Errorf("failed to update settlement run: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return ErrConcurrencyConflict
	}
	run.Version = newVersion
	run.UpdatedAt = updatedAt
	return nil
}

func (r *settlementRunRepository) ListByTenant(ctx context.Context, tenantID, partnerID, status string, limit int, cursor string) ([]settlementrun.SettlementRun, string, error) {
	db := GetQueryer(ctx, r.pool)
	if limit <= 0 || limit > 100 {
		limit = 50
	}

	query := `SELECT run_id, tenant_id, brand_id, partner_id, partner_name, status,
	                 period_start, period_end, total_cost_minor_units, total_revenue_minor_units,
	                 net_settlement_minor_units, currency_code, settlement_currency, cost_line_count,
	                 created_at, version
	          FROM settlement.settlement_runs
	          WHERE tenant_id = $1::uuid AND deleted_at IS NULL`
	args := []any{tenantID}
	argIdx := 2

	if partnerID != "" {
		query += fmt.Sprintf(" AND partner_id = $%d::uuid", argIdx)
		args = append(args, partnerID)
		argIdx++
	}
	if status != "" {
		query += fmt.Sprintf(" AND status = $%d", argIdx)
		args = append(args, status)
		argIdx++
	}
	if cursor != "" {
		query += fmt.Sprintf(" AND run_id > $%d::uuid", argIdx)
		args = append(args, cursor)
		argIdx++
	}

	query += fmt.Sprintf(" ORDER BY created_at DESC LIMIT $%d", argIdx)
	args = append(args, limit+1)

	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()

	var runs []settlementrun.SettlementRun
	for rows.Next() {
		var sr settlementrun.SettlementRun
		var settlementCurrency *string
		err := rows.Scan(
			&sr.ID, &sr.TenantID, &sr.BrandID, &sr.PartnerID, &sr.PartnerName, &sr.Status,
			&sr.PeriodStart, &sr.PeriodEnd, &sr.TotalCostMinorUnits, &sr.TotalRevenueMinorUnits,
			&sr.NetSettlementMinorUnits, &sr.CurrencyCode, &settlementCurrency, &sr.CostLineCount,
			&sr.CreatedAt, &sr.Version,
		)
		if err != nil {
			return nil, "", err
		}
		if settlementCurrency != nil {
			sr.SettlementCurrency = *settlementCurrency
		} else {
			sr.SettlementCurrency = sr.CurrencyCode
		}
		runs = append(runs, sr)
	}

	var nextCursor string
	if len(runs) > limit {
		nextCursor = runs[limit-1].ID
		runs = runs[:limit]
	}
	return runs, nextCursor, rows.Err()
}

func (r *settlementRunRepository) ListByPartner(ctx context.Context, tenantID, partnerID string, limit int) ([]settlementrun.SettlementRun, error) {
	db := GetQueryer(ctx, r.pool)
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	query := `SELECT run_id, tenant_id, brand_id, partner_id, partner_name, status,
	                 period_start, period_end, total_cost_minor_units, total_revenue_minor_units,
	                 net_settlement_minor_units, currency_code, settlement_currency, cost_line_count,
	                 created_at, version
	          FROM settlement.settlement_runs
	          WHERE tenant_id = $1::uuid AND partner_id = $2::uuid AND deleted_at IS NULL
	          ORDER BY created_at DESC LIMIT $3`

	rows, err := db.Query(ctx, query, tenantID, partnerID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var runs []settlementrun.SettlementRun
	for rows.Next() {
		var sr settlementrun.SettlementRun
		var settlementCurrency *string
		err := rows.Scan(
			&sr.ID, &sr.TenantID, &sr.BrandID, &sr.PartnerID, &sr.PartnerName, &sr.Status,
			&sr.PeriodStart, &sr.PeriodEnd, &sr.TotalCostMinorUnits, &sr.TotalRevenueMinorUnits,
			&sr.NetSettlementMinorUnits, &sr.CurrencyCode, &settlementCurrency, &sr.CostLineCount,
			&sr.CreatedAt, &sr.Version,
		)
		if err != nil {
			return nil, err
		}
		if settlementCurrency != nil {
			sr.SettlementCurrency = *settlementCurrency
		} else {
			sr.SettlementCurrency = sr.CurrencyCode
		}
		runs = append(runs, sr)
	}
	return runs, rows.Err()
}

func (r *settlementRunRepository) CountByStatus(ctx context.Context, tenantID string) (map[string]int, error) {
	db := GetQueryer(ctx, r.pool)
	query := `SELECT status, COUNT(*) FROM settlement.settlement_runs WHERE tenant_id = $1::uuid AND deleted_at IS NULL GROUP BY status`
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
