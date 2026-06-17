package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/tax-jurisdiction/internal/domain/taxdecision"
)

type taxDecisionRepository struct {
	pool *pgxpool.Pool
}

func NewTaxDecisionRepository(pool *pgxpool.Pool) taxdecision.TaxDecisionRepository {
	return &taxDecisionRepository{pool: pool}
}

func (r *taxDecisionRepository) Create(ctx context.Context, d *taxdecision.TaxDecision) error {
	db := GetQueryer(ctx, r.pool)

	if d.DecidedAt.IsZero() {
		d.DecidedAt = time.Now().UTC()
	}
	if d.Version == 0 {
		d.Version = 1
	}
	if d.DataResidencyRegion == "" {
		d.DataResidencyRegion = "us-east-1"
	}

	breakdownJSON, err := json.Marshal(d.Breakdown)
	if err != nil {
		return fmt.Errorf("marshal tax_breakdown: %w", err)
	}
	rawResponseJSON, err := json.Marshal(d.ProviderRawResponse)
	if err != nil {
		return fmt.Errorf("marshal provider_raw_response: %w", err)
	}

	query := `
		INSERT INTO tax.decisions (
			tax_decision_id, tenant_id, brand_id, data_residency_region,
			jurisdiction_code, country_code, aggregate_type, aggregate_id,
			tax_category, usage_type, provider_name, policy_version_id,
			provider_request_id, provider_raw_response,
			taxable_amount_minor_units, tax_amount_minor_units, currency_code, rounding_policy_id,
			tax_breakdown, is_fallback, fallback_reason, exemption_id,
			immutable_after_status, evidence_id,
			correlation_id, causation_id, trace_id, decided_at, version
		)
		VALUES (
			COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()),
			$2::uuid, $3::uuid, $4,
			$5, $6, $7, $8::uuid,
			$9, $10, $11, $12,
			$13, $14::jsonb,
			$15, $16, $17, $18,
			$19::jsonb, $20, $21, NULLIF($22, '')::uuid,
			$23, $24,
			$25, $26, $27, $28, $29
		)
		RETURNING tax_decision_id, decided_at
	`

	err = db.QueryRow(ctx, query,
		d.ID, d.TenantID, d.BrandID, d.DataResidencyRegion,
		d.JurisdictionCode, d.CountryCode, d.AggregateType, d.AggregateID,
		d.TaxCategory, nullableText(d.UsageType), d.ProviderName, d.PolicyVersionID,
		nullableText(d.ProviderRequestID), string(rawResponseJSON),
		d.TaxableAmountMinorUnits, d.TaxAmountMinorUnits, d.CurrencyCode, d.RoundingPolicyID,
		string(breakdownJSON), d.IsFallback, nullableText(d.FallbackReason), d.ExemptionID,
		d.ImmutableAfterStatus, nullableText(d.EvidenceID),
		nullableText(d.CorrelationID), nullableText(d.CausationID), nullableText(d.TraceID), d.DecidedAt, d.Version,
	).Scan(&d.ID, &d.DecidedAt)
	if err != nil {
		return fmt.Errorf("failed to create tax decision: %w", err)
	}
	return nil
}

func (r *taxDecisionRepository) GetByID(ctx context.Context, tenantID, id string) (*taxdecision.TaxDecision, error) {
	db := GetQueryer(ctx, r.pool)
	query := selectDecisionColumns + ` WHERE tax_decision_id = $1::uuid AND tenant_id = $2::uuid`
	d, err := scanDecision(db.QueryRow(ctx, query, id, tenantID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return d, nil
}

func (r *taxDecisionRepository) ListByAggregate(ctx context.Context, tenantID, aggregateType, aggregateID string) ([]taxdecision.TaxDecision, error) {
	db := GetQueryer(ctx, r.pool)
	query := selectDecisionColumns + `
		WHERE tenant_id = $1::uuid AND aggregate_type = $2 AND aggregate_id = $3::uuid
		ORDER BY decided_at DESC`
	rows, err := db.Query(ctx, query, tenantID, aggregateType, aggregateID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanDecisions(rows)
}

func (r *taxDecisionRepository) ListByTenant(ctx context.Context, tenantID, jurisdictionCode string, limit int, cursor string) ([]taxdecision.TaxDecision, string, error) {
	db := GetQueryer(ctx, r.pool)
	if limit <= 0 || limit > 100 {
		limit = 50
	}

	query := selectDecisionColumns + ` WHERE tenant_id = $1::uuid`
	args := []any{tenantID}
	argIdx := 2

	if jurisdictionCode != "" {
		query += fmt.Sprintf(" AND jurisdiction_code = $%d", argIdx)
		args = append(args, jurisdictionCode)
		argIdx++
	}
	if cursor != "" {
		query += fmt.Sprintf(" AND tax_decision_id > $%d::uuid", argIdx)
		args = append(args, cursor)
		argIdx++
	}
	query += fmt.Sprintf(" ORDER BY decided_at DESC LIMIT $%d", argIdx)
	args = append(args, limit+1)

	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()

	decisions, err := scanDecisions(rows)
	if err != nil {
		return nil, "", err
	}

	var nextCursor string
	if len(decisions) > limit {
		nextCursor = decisions[limit-1].ID
		decisions = decisions[:limit]
	}
	return decisions, nextCursor, nil
}

func (r *taxDecisionRepository) CountByJurisdiction(ctx context.Context, tenantID string) (map[string]int, error) {
	db := GetQueryer(ctx, r.pool)
	query := `SELECT jurisdiction_code, COUNT(*) FROM tax.decisions WHERE tenant_id = $1::uuid GROUP BY jurisdiction_code`
	rows, err := db.Query(ctx, query, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	counts := make(map[string]int)
	for rows.Next() {
		var code string
		var cnt int
		if err := rows.Scan(&code, &cnt); err != nil {
			return nil, err
		}
		counts[code] = cnt
	}
	return counts, rows.Err()
}

func (r *taxDecisionRepository) CountFallbacks(ctx context.Context, tenantID string) (int, error) {
	db := GetQueryer(ctx, r.pool)
	var n int
	err := db.QueryRow(ctx, `SELECT COUNT(*) FROM tax.decisions WHERE tenant_id = $1::uuid AND is_fallback = TRUE`, tenantID).Scan(&n)
	return n, err
}

// ─── Scan helpers ─────────────────────────────────────────────────────────

const selectDecisionColumns = `
	SELECT tax_decision_id, tenant_id, brand_id, data_residency_region,
	       jurisdiction_code, country_code, aggregate_type, aggregate_id,
	       tax_category, usage_type, provider_name, policy_version_id,
	       provider_request_id, provider_raw_response,
	       taxable_amount_minor_units, tax_amount_minor_units, currency_code, rounding_policy_id,
	       tax_breakdown, is_fallback, fallback_reason, exemption_id,
	       immutable_after_status, evidence_id,
	       correlation_id, causation_id, trace_id, decided_at, version
	FROM tax.decisions`

func scanDecisions(rows pgx.Rows) ([]taxdecision.TaxDecision, error) {
	var out []taxdecision.TaxDecision
	for rows.Next() {
		d, err := scanDecision(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

func scanDecision(row rowScanner) (*taxdecision.TaxDecision, error) {
	var d taxdecision.TaxDecision
	var breakdownJSON, rawResponseJSON []byte
	var usageType, providerRequestID, fallbackReason, exemptionID *string
	var immutableAfterStatus, evidenceID, correlationID, causationID, traceID *string

	err := row.Scan(
		&d.ID, &d.TenantID, &d.BrandID, &d.DataResidencyRegion,
		&d.JurisdictionCode, &d.CountryCode, &d.AggregateType, &d.AggregateID,
		&d.TaxCategory, &usageType, &d.ProviderName, &d.PolicyVersionID,
		&providerRequestID, &rawResponseJSON,
		&d.TaxableAmountMinorUnits, &d.TaxAmountMinorUnits, &d.CurrencyCode, &d.RoundingPolicyID,
		&breakdownJSON, &d.IsFallback, &fallbackReason, &exemptionID,
		&immutableAfterStatus, &evidenceID,
		&correlationID, &causationID, &traceID, &d.DecidedAt, &d.Version,
	)
	if err != nil {
		return nil, err
	}

	if len(breakdownJSON) > 0 {
		_ = json.Unmarshal(breakdownJSON, &d.Breakdown)
	}
	if len(rawResponseJSON) > 0 {
		_ = json.Unmarshal(rawResponseJSON, &d.ProviderRawResponse)
	}
	d.UsageType = derefString(usageType)
	d.ProviderRequestID = derefString(providerRequestID)
	d.FallbackReason = derefString(fallbackReason)
	d.ExemptionID = derefString(exemptionID)
	d.ImmutableAfterStatus = derefString(immutableAfterStatus)
	d.EvidenceID = derefString(evidenceID)
	d.CorrelationID = derefString(correlationID)
	d.CausationID = derefString(causationID)
	d.TraceID = derefString(traceID)
	return &d, nil
}
