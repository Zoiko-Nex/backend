package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/partner-settlement/internal/domain/costline"
)

var ErrConcurrencyConflict = errors.New("concurrency conflict: entity version mismatch")

type costLineRepository struct {
	pool *pgxpool.Pool
}

func NewPartnerCostLineRepository(pool *pgxpool.Pool) costline.PartnerCostLineRepository {
	return &costLineRepository{pool: pool}
}

func (r *costLineRepository) Create(ctx context.Context, cl *costline.PartnerCostLine) error {
	db := GetQueryer(ctx, r.pool)

	if cl.CreatedAt.IsZero() {
		cl.CreatedAt = time.Now().UTC()
	}
	if cl.UpdatedAt.IsZero() {
		cl.UpdatedAt = time.Now().UTC()
	}
	if cl.RecordedAt.IsZero() {
		cl.RecordedAt = time.Now().UTC()
	}
	if cl.Status == "" {
		cl.Status = costline.StatusActive
	}
	if cl.Version == 0 {
		cl.Version = 1
	}
	if cl.DataResidencyRegion == "" {
		cl.DataResidencyRegion = "us-east-1"
	}

	query := `
		INSERT INTO settlement.partner_cost_lines (
			cost_line_id, tenant_id, brand_id, country_code, jurisdiction_code,
			data_residency_region, partner_id, partner_name,
			rated_charge_id, invoice_id, settlement_type, status,
			cost_amount_minor_units, revenue_amount_minor_units, share_percentage,
			currency_code, rounding_policy_id,
			fx_rate_id, fx_rate_source, fx_rate_timestamp, settlement_period,
			reversed_cost_line_id, reversal_reason,
			correlation_id, causation_id, source_system, trace_id, evidence_id,
			ledger_entry_id, policy_version_id, workflow_id, immutable_after_status,
			version, recorded_at, created_at, created_by, updated_at, updated_by
		)
		VALUES (
			COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()),
			$2::uuid, $3::uuid, $4, $5,
			$6, $7::uuid, $8,
			NULLIF($9, '')::uuid, NULLIF($10, '')::uuid, $11, $12,
			$13, $14, $15::numeric,
			$16, $17,
			$18, $19, $20, $21,
			NULLIF($22, '')::uuid, $23,
			$24, $25, $26, $27, $28,
			$29, $30, $31, $32,
			$33, $34, $35, $36, $37, $38
		)
		RETURNING cost_line_id, created_at, updated_at
	`

	err := db.QueryRow(ctx, query,
		cl.ID, cl.TenantID, cl.BrandID, cl.CountryCode, cl.JurisdictionCode,
		cl.DataResidencyRegion, cl.PartnerID, cl.PartnerName,
		cl.RatedChargeID, cl.InvoiceID, cl.SettlementType, cl.Status,
		cl.CostAmountMinorUnits, cl.RevenueAmountMinorUnits, nullableText(ptrToStr(cl.SharePercentage)),
		cl.CurrencyCode, cl.RoundingPolicyID,
		nullableText(cl.FxRateID), nullableText(cl.FxRateSource), cl.FxRateTimestamp, nullableText(cl.SettlementPeriod),
		cl.ReversedCostLineID, nullableText(cl.ReversalReason),
		cl.CorrelationID, cl.CausationID, cl.SourceSystem, cl.TraceID, cl.EvidenceID,
		cl.LedgerEntryID, cl.PolicyVersionID, cl.WorkflowID, cl.ImmutableAfterStatus,
		cl.Version, cl.RecordedAt, cl.CreatedAt, cl.CreatedBy, cl.UpdatedAt, cl.UpdatedBy,
	).Scan(&cl.ID, &cl.CreatedAt, &cl.UpdatedAt)

	if err != nil {
		return fmt.Errorf("failed to create partner cost line: %w", err)
	}
	return nil
}

func (r *costLineRepository) GetByID(ctx context.Context, tenantID, id string) (*costline.PartnerCostLine, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT cost_line_id, tenant_id, brand_id, country_code, jurisdiction_code,
		       data_residency_region, partner_id, partner_name,
		       rated_charge_id, invoice_id, settlement_type, status,
		       cost_amount_minor_units, revenue_amount_minor_units, share_percentage,
		       currency_code, rounding_policy_id,
		       fx_rate_id, fx_rate_source, fx_rate_timestamp, settlement_period,
		       reversed_cost_line_id, reversal_reason,
		       correlation_id, causation_id, source_system, trace_id, evidence_id,
		       ledger_entry_id, policy_version_id, workflow_id, immutable_after_status,
		       version, recorded_at, created_at, created_by, updated_at, updated_by
		FROM settlement.partner_cost_lines
		WHERE cost_line_id = $1::uuid AND tenant_id = $2::uuid
	`

	var cl costline.PartnerCostLine
	var ratedChargeID, invoiceID, settlementPeriod *string
	var sharePct *string
	var fxRateID, fxRateSource *string
	var reversedID, reversalReason *string
	var correlationID, causationID, sourceSystem, traceID, evidenceID *string
	var ledgerEntryID, policyVersionID, workflowID, immutableAfter *string
	var createdBy, updatedBy *string

	err := db.QueryRow(ctx, query, id, tenantID).Scan(
		&cl.ID, &cl.TenantID, &cl.BrandID, &cl.CountryCode, &cl.JurisdictionCode,
		&cl.DataResidencyRegion, &cl.PartnerID, &cl.PartnerName,
		&ratedChargeID, &invoiceID, &cl.SettlementType, &cl.Status,
		&cl.CostAmountMinorUnits, &cl.RevenueAmountMinorUnits, &sharePct,
		&cl.CurrencyCode, &cl.RoundingPolicyID,
		&fxRateID, &fxRateSource, &cl.FxRateTimestamp, &settlementPeriod,
		&reversedID, &reversalReason,
		&correlationID, &causationID, &sourceSystem, &traceID, &evidenceID,
		&ledgerEntryID, &policyVersionID, &workflowID, &immutableAfter,
		&cl.Version, &cl.RecordedAt, &cl.CreatedAt, &createdBy, &cl.UpdatedAt, &updatedBy,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get partner cost line: %w", err)
	}

	cl.RatedChargeID = derefString(ratedChargeID)
	cl.InvoiceID = derefString(invoiceID)
	cl.SharePercentage = sharePct
	cl.FxRateID = derefString(fxRateID)
	cl.FxRateSource = derefString(fxRateSource)
	cl.SettlementPeriod = derefString(settlementPeriod)
	cl.ReversedCostLineID = derefString(reversedID)
	cl.ReversalReason = derefString(reversalReason)
	cl.CorrelationID = derefString(correlationID)
	cl.CausationID = derefString(causationID)
	cl.SourceSystem = derefString(sourceSystem)
	cl.TraceID = derefString(traceID)
	cl.EvidenceID = derefString(evidenceID)
	cl.LedgerEntryID = derefString(ledgerEntryID)
	cl.PolicyVersionID = derefString(policyVersionID)
	cl.WorkflowID = derefString(workflowID)
	cl.ImmutableAfterStatus = derefString(immutableAfter)
	cl.CreatedBy = derefString(createdBy)
	cl.UpdatedBy = derefString(updatedBy)

	return &cl, nil
}

func (r *costLineRepository) Update(ctx context.Context, cl *costline.PartnerCostLine) error {
	db := GetQueryer(ctx, r.pool)
	currentVersion := cl.Version
	newVersion := currentVersion + 1
	updatedAt := time.Now().UTC()

	query := `
		UPDATE settlement.partner_cost_lines
		SET status = $1, version = $2, updated_at = $3, updated_by = $4
		WHERE cost_line_id = $5::uuid AND tenant_id = $6::uuid AND version = $7
	`

	cmd, err := db.Exec(ctx, query,
		cl.Status, newVersion, updatedAt, cl.UpdatedBy,
		cl.ID, cl.TenantID, currentVersion,
	)
	if err != nil {
		return fmt.Errorf("failed to update partner cost line: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return ErrConcurrencyConflict
	}

	cl.Version = newVersion
	cl.UpdatedAt = updatedAt
	return nil
}

func (r *costLineRepository) ListByTenant(ctx context.Context, tenantID, partnerID, settlementType, status string, limit int, cursor string) ([]costline.PartnerCostLine, string, error) {
	db := GetQueryer(ctx, r.pool)
	if limit <= 0 || limit > 100 {
		limit = 50
	}

	query := `SELECT cost_line_id, tenant_id, brand_id, partner_id, partner_name,
	                 settlement_type, status, cost_amount_minor_units, revenue_amount_minor_units,
	                 currency_code, recorded_at, version
	          FROM settlement.partner_cost_lines
	          WHERE tenant_id = $1::uuid`
	args := []any{tenantID}
	argIdx := 2

	if partnerID != "" {
		query += fmt.Sprintf(" AND partner_id = $%d::uuid", argIdx)
		args = append(args, partnerID)
		argIdx++
	}
	if settlementType != "" {
		query += fmt.Sprintf(" AND settlement_type = $%d", argIdx)
		args = append(args, settlementType)
		argIdx++
	}
	if status != "" {
		query += fmt.Sprintf(" AND status = $%d", argIdx)
		args = append(args, status)
		argIdx++
	}
	if cursor != "" {
		query += fmt.Sprintf(" AND cost_line_id > $%d::uuid", argIdx)
		args = append(args, cursor)
		argIdx++
	}

	query += fmt.Sprintf(" ORDER BY recorded_at DESC LIMIT $%d", argIdx)
	args = append(args, limit+1)

	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()

	var lines []costline.PartnerCostLine
	for rows.Next() {
		var cl costline.PartnerCostLine
		err := rows.Scan(
			&cl.ID, &cl.TenantID, &cl.BrandID, &cl.PartnerID, &cl.PartnerName,
			&cl.SettlementType, &cl.Status, &cl.CostAmountMinorUnits, &cl.RevenueAmountMinorUnits,
			&cl.CurrencyCode, &cl.RecordedAt, &cl.Version,
		)
		if err != nil {
			return nil, "", err
		}
		lines = append(lines, cl)
	}

	var nextCursor string
	if len(lines) > limit {
		nextCursor = lines[limit-1].ID
		lines = lines[:limit]
	}
	return lines, nextCursor, rows.Err()
}

func (r *costLineRepository) ListByPartner(ctx context.Context, tenantID, partnerID string, limit int) ([]costline.PartnerCostLine, error) {
	db := GetQueryer(ctx, r.pool)
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	query := `SELECT cost_line_id, tenant_id, brand_id, partner_id, partner_name,
	                 settlement_type, status, cost_amount_minor_units, revenue_amount_minor_units,
	                 currency_code, recorded_at, version
	          FROM settlement.partner_cost_lines
	          WHERE tenant_id = $1::uuid AND partner_id = $2::uuid
	          ORDER BY recorded_at DESC LIMIT $3`

	rows, err := db.Query(ctx, query, tenantID, partnerID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var lines []costline.PartnerCostLine
	for rows.Next() {
		var cl costline.PartnerCostLine
		err := rows.Scan(
			&cl.ID, &cl.TenantID, &cl.BrandID, &cl.PartnerID, &cl.PartnerName,
			&cl.SettlementType, &cl.Status, &cl.CostAmountMinorUnits, &cl.RevenueAmountMinorUnits,
			&cl.CurrencyCode, &cl.RecordedAt, &cl.Version,
		)
		if err != nil {
			return nil, err
		}
		lines = append(lines, cl)
	}
	return lines, rows.Err()
}

// Sums cover every line, whatever its status: a reversal is an ACTIVE line
// with the negated amount beside its REVERSED original, so the two cancel.
// Summing ACTIVE lines only would subtract a reversed amount twice.

func (r *costLineRepository) SumByPartner(ctx context.Context, tenantID, partnerID, currencyCode string) (int64, error) {
	db := GetQueryer(ctx, r.pool)
	query := `SELECT COALESCE(SUM(cost_amount_minor_units), 0) FROM settlement.partner_cost_lines
	          WHERE tenant_id = $1::uuid AND partner_id = $2::uuid AND currency_code = $3`
	var total int64
	err := db.QueryRow(ctx, query, tenantID, partnerID, currencyCode).Scan(&total)
	return total, err
}

func (r *costLineRepository) SumBySettlementType(ctx context.Context, tenantID, currencyCode string) (map[string]int64, error) {
	db := GetQueryer(ctx, r.pool)
	query := `SELECT settlement_type, COALESCE(SUM(cost_amount_minor_units), 0) as total
	          FROM settlement.partner_cost_lines
	          WHERE tenant_id = $1::uuid AND currency_code = $2
	          GROUP BY settlement_type`
	rows, err := db.Query(ctx, query, tenantID, currencyCode)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	sums := make(map[string]int64)
	for rows.Next() {
		var stype string
		var total int64
		if err := rows.Scan(&stype, &total); err != nil {
			return nil, err
		}
		sums[stype] = total
	}
	return sums, rows.Err()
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

func ptrToStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// SummariseRun sums the partner's lines recorded within [from, to] in
// currencyCode (every status, so reversals cancel), and counts the partner's
// lines in that period in any other currency.
func (r *costLineRepository) SummariseRun(ctx context.Context, tenantID, partnerID, currencyCode string, from, to time.Time) (costline.RunSummary, error) {
	db := GetQueryer(ctx, r.pool)
	query := `SELECT
	              COALESCE(SUM(cost_amount_minor_units) FILTER (WHERE currency_code = $3), 0)::bigint,
	              COALESCE(SUM(revenue_amount_minor_units) FILTER (WHERE currency_code = $3), 0)::bigint,
	              COUNT(*) FILTER (WHERE currency_code = $3),
	              COUNT(*) FILTER (WHERE currency_code <> $3)
	          FROM settlement.partner_cost_lines
	          WHERE tenant_id = $1::uuid AND partner_id = $2::uuid
	            AND recorded_at BETWEEN $4 AND $5`
	var s costline.RunSummary
	err := db.QueryRow(ctx, query, tenantID, partnerID, currencyCode, from, to).
		Scan(&s.CostMinorUnits, &s.RevenueMinorUnits, &s.Lines, &s.OtherCurrencyLines)
	return s, err
}
