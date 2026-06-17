package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/tax-jurisdiction/internal/domain/jurisdiction"
)

type jurisdictionPolicyRepository struct {
	pool *pgxpool.Pool
}

func NewJurisdictionPolicyRepository(pool *pgxpool.Pool) jurisdiction.JurisdictionPolicyRepository {
	return &jurisdictionPolicyRepository{pool: pool}
}

func (r *jurisdictionPolicyRepository) Create(ctx context.Context, p *jurisdiction.JurisdictionPolicy) error {
	db := GetQueryer(ctx, r.pool)

	now := time.Now().UTC()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = now
	}
	if p.EffectiveFrom.IsZero() {
		p.EffectiveFrom = now
	}
	if p.DataResidencyRegion == "" {
		p.DataResidencyRegion = "us-east-1"
	}

	categoryMapJSON, err := json.Marshal(p.TaxCategoryMap)
	if err != nil {
		return fmt.Errorf("marshal tax_category_map: %w", err)
	}
	reportingDutyJSON, err := marshalNullableMap(p.ReportingDuty)
	if err != nil {
		return fmt.Errorf("marshal reporting_duty: %w", err)
	}

	query := `
		INSERT INTO tax.jurisdiction_policies (
			policy_id, tenant_id, brand_id, data_residency_region,
			jurisdiction_code, country_code, provider_name, policy_version,
			tax_category_map, currency_code, invoice_language_code, invoice_locale_code,
			rounding_policy_id, reporting_duty, pii_msisdn_classified,
			status, effective_from, effective_to, correlation_id, created_at, updated_at
		)
		VALUES (
			COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()),
			$2::uuid, $3::uuid, $4,
			$5, $6, $7, $8,
			$9::jsonb, $10, $11, $12,
			$13, $14::jsonb, $15,
			$16, $17, $18, $19, $20, $21
		)
		RETURNING policy_id, created_at, updated_at
	`

	err = db.QueryRow(ctx, query,
		p.ID, p.TenantID, p.BrandID, p.DataResidencyRegion,
		p.JurisdictionCode, p.CountryCode, p.ProviderName, p.PolicyVersion,
		string(categoryMapJSON), p.CurrencyCode, p.InvoiceLanguageCode, p.InvoiceLocaleCode,
		p.RoundingPolicyID, reportingDutyJSON, p.PIIMsisdnClassified,
		p.Status, p.EffectiveFrom, p.EffectiveTo, nullableText(p.CorrelationID), p.CreatedAt, p.UpdatedAt,
	).Scan(&p.ID, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return fmt.Errorf("failed to create jurisdiction policy: %w", err)
	}
	return nil
}

func (r *jurisdictionPolicyRepository) GetByID(ctx context.Context, tenantID, id string) (*jurisdiction.JurisdictionPolicy, error) {
	db := GetQueryer(ctx, r.pool)
	query := selectPolicyColumns + ` WHERE policy_id = $1::uuid AND tenant_id = $2::uuid`
	return scanPolicyRow(db.QueryRow(ctx, query, id, tenantID))
}

func (r *jurisdictionPolicyRepository) GetActiveByJurisdiction(ctx context.Context, tenantID, jurisdictionCode string) (*jurisdiction.JurisdictionPolicy, error) {
	db := GetQueryer(ctx, r.pool)
	query := selectPolicyColumns + `
		WHERE tenant_id = $1::uuid AND jurisdiction_code = $2 AND status = 'ACTIVE'
		ORDER BY effective_from DESC
		LIMIT 1`
	return scanPolicyRow(db.QueryRow(ctx, query, tenantID, jurisdictionCode))
}

func (r *jurisdictionPolicyRepository) Update(ctx context.Context, p *jurisdiction.JurisdictionPolicy) error {
	db := GetQueryer(ctx, r.pool)
	p.UpdatedAt = time.Now().UTC()

	categoryMapJSON, err := json.Marshal(p.TaxCategoryMap)
	if err != nil {
		return fmt.Errorf("marshal tax_category_map: %w", err)
	}

	query := `
		UPDATE tax.jurisdiction_policies
		SET provider_name = $1, policy_version = $2, tax_category_map = $3::jsonb,
		    currency_code = $4, invoice_language_code = $5, invoice_locale_code = $6,
		    rounding_policy_id = $7, status = $8, effective_from = $9, effective_to = $10,
		    updated_at = $11
		WHERE policy_id = $12::uuid AND tenant_id = $13::uuid
	`
	cmd, err := db.Exec(ctx, query,
		p.ProviderName, p.PolicyVersion, string(categoryMapJSON),
		p.CurrencyCode, p.InvoiceLanguageCode, p.InvoiceLocaleCode,
		p.RoundingPolicyID, p.Status, p.EffectiveFrom, p.EffectiveTo,
		p.UpdatedAt, p.ID, p.TenantID,
	)
	if err != nil {
		return fmt.Errorf("failed to update jurisdiction policy: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return jurisdiction.ErrPolicyNotFound
	}
	return nil
}

func (r *jurisdictionPolicyRepository) ListByTenant(ctx context.Context, tenantID, jurisdictionCode, status string, limit int, cursor string) ([]jurisdiction.JurisdictionPolicy, string, error) {
	db := GetQueryer(ctx, r.pool)
	if limit <= 0 || limit > 100 {
		limit = 50
	}

	query := selectPolicyColumns + ` WHERE tenant_id = $1::uuid`
	args := []any{tenantID}
	argIdx := 2

	if jurisdictionCode != "" {
		query += fmt.Sprintf(" AND jurisdiction_code = $%d", argIdx)
		args = append(args, jurisdictionCode)
		argIdx++
	}
	if status != "" {
		query += fmt.Sprintf(" AND status = $%d", argIdx)
		args = append(args, status)
		argIdx++
	}
	if cursor != "" {
		query += fmt.Sprintf(" AND policy_id > $%d::uuid", argIdx)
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

	var policies []jurisdiction.JurisdictionPolicy
	for rows.Next() {
		p, err := scanPolicy(rows)
		if err != nil {
			return nil, "", err
		}
		policies = append(policies, *p)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}

	var nextCursor string
	if len(policies) > limit {
		nextCursor = policies[limit-1].ID
		policies = policies[:limit]
	}
	return policies, nextCursor, nil
}

// ─── Scan helpers ─────────────────────────────────────────────────────────

const selectPolicyColumns = `
	SELECT policy_id, tenant_id, brand_id, data_residency_region,
	       jurisdiction_code, country_code, provider_name, policy_version,
	       tax_category_map, currency_code, invoice_language_code, invoice_locale_code,
	       rounding_policy_id, reporting_duty, pii_msisdn_classified,
	       status, effective_from, effective_to, correlation_id, created_at, updated_at
	FROM tax.jurisdiction_policies`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanPolicyRow(row pgx.Row) (*jurisdiction.JurisdictionPolicy, error) {
	p, err := scanPolicy(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return p, nil
}

func scanPolicy(row rowScanner) (*jurisdiction.JurisdictionPolicy, error) {
	var p jurisdiction.JurisdictionPolicy
	var categoryMapJSON []byte
	var reportingDutyJSON []byte
	var correlationID *string

	err := row.Scan(
		&p.ID, &p.TenantID, &p.BrandID, &p.DataResidencyRegion,
		&p.JurisdictionCode, &p.CountryCode, &p.ProviderName, &p.PolicyVersion,
		&categoryMapJSON, &p.CurrencyCode, &p.InvoiceLanguageCode, &p.InvoiceLocaleCode,
		&p.RoundingPolicyID, &reportingDutyJSON, &p.PIIMsisdnClassified,
		&p.Status, &p.EffectiveFrom, &p.EffectiveTo, &correlationID, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}

	if len(categoryMapJSON) > 0 {
		if err := json.Unmarshal(categoryMapJSON, &p.TaxCategoryMap); err != nil {
			return nil, fmt.Errorf("unmarshal tax_category_map: %w", err)
		}
	}
	if len(reportingDutyJSON) > 0 {
		_ = json.Unmarshal(reportingDutyJSON, &p.ReportingDuty)
	}
	p.CorrelationID = derefString(correlationID)
	return &p, nil
}

func marshalNullableMap(m map[string]any) (any, error) {
	if len(m) == 0 {
		return nil, nil
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	return string(b), nil
}
