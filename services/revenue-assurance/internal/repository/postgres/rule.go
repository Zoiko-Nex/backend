package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/revenue-assurance/internal/domain/rule"
)

type assuranceRuleRepository struct {
	pool *pgxpool.Pool
}

func NewAssuranceRuleRepository(pool *pgxpool.Pool) rule.AssuranceRuleRepository {
	return &assuranceRuleRepository{pool: pool}
}

func (r *assuranceRuleRepository) Create(ctx context.Context, ar *rule.AssuranceRule) error {
	db := GetQueryer(ctx, r.pool)

	if ar.CreatedAt.IsZero() {
		ar.CreatedAt = time.Now().UTC()
	}
	if ar.UpdatedAt.IsZero() {
		ar.UpdatedAt = time.Now().UTC()
	}
	if ar.Status == "" {
		ar.Status = rule.RuleStatusDraft
	}
	if ar.Version == 0 {
		ar.Version = 1
	}
	if ar.DataResidencyRegion == "" {
		ar.DataResidencyRegion = "us-east-1"
	}

	query := `
		INSERT INTO assurance.assurance_rules (
			rule_id, tenant_id, brand_id, data_residency_region,
			name, description, rule_type, status,
			config_json, applicable_run_type,
			correlation_id, evidence_id,
			version, created_at, created_by, updated_at, updated_by
		)
		VALUES (
			COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()),
			$2::uuid, $3::uuid, $4,
			$5, $6, $7, $8,
			$9::jsonb, $10,
			$11, $12,
			$13, $14, $15, $16, $17
		)
		RETURNING rule_id, created_at, updated_at
	`

	err := db.QueryRow(ctx, query,
		ar.ID, ar.TenantID, ar.BrandID, ar.DataResidencyRegion,
		ar.Name, nullableText(ar.Description), ar.RuleType, ar.Status,
		ar.ConfigJSON, nullableText(ar.ApplicableRunType),
		ar.CorrelationID, ar.EvidenceID,
		ar.Version, ar.CreatedAt, ar.CreatedBy, ar.UpdatedAt, ar.UpdatedBy,
	).Scan(&ar.ID, &ar.CreatedAt, &ar.UpdatedAt)

	if err != nil {
		return fmt.Errorf("failed to create assurance rule: %w", err)
	}
	return nil
}

func (r *assuranceRuleRepository) GetByID(ctx context.Context, tenantID, id string) (*rule.AssuranceRule, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT rule_id, tenant_id, brand_id, data_residency_region,
		       name, description, rule_type, status,
		       config_json, applicable_run_type,
		       correlation_id, evidence_id,
		       version, created_at, created_by, updated_at, updated_by, deleted_at, deleted_by
		FROM assurance.assurance_rules
		WHERE rule_id = $1::uuid AND tenant_id = $2::uuid AND deleted_at IS NULL
	`

	var ar rule.AssuranceRule
	var description, applicableRunType, correlationID, evidenceID *string
	var createdBy, updatedBy, deletedBy *string

	err := db.QueryRow(ctx, query, id, tenantID).Scan(
		&ar.ID, &ar.TenantID, &ar.BrandID, &ar.DataResidencyRegion,
		&ar.Name, &description, &ar.RuleType, &ar.Status,
		&ar.ConfigJSON, &applicableRunType,
		&correlationID, &evidenceID,
		&ar.Version, &ar.CreatedAt, &createdBy, &ar.UpdatedAt, &updatedBy, &ar.DeletedAt, &deletedBy,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get assurance rule: %w", err)
	}

	ar.Description = derefString(description)
	ar.ApplicableRunType = derefString(applicableRunType)
	ar.CorrelationID = derefString(correlationID)
	ar.EvidenceID = derefString(evidenceID)
	ar.CreatedBy = derefString(createdBy)
	ar.UpdatedBy = derefString(updatedBy)
	ar.DeletedBy = derefString(deletedBy)

	return &ar, nil
}

func (r *assuranceRuleRepository) Update(ctx context.Context, ar *rule.AssuranceRule) error {
	db := GetQueryer(ctx, r.pool)

	currentVersion := ar.Version
	newVersion := currentVersion + 1
	updatedAt := time.Now().UTC()

	query := `
		UPDATE assurance.assurance_rules
		SET name = $1, description = $2, status = $3,
		    config_json = $4::jsonb, applicable_run_type = $5,
		    version = $6, updated_at = $7, updated_by = $8
		WHERE rule_id = $9::uuid AND tenant_id = $10::uuid AND version = $11
		      AND deleted_at IS NULL
	`

	cmd, err := db.Exec(ctx, query,
		ar.Name, nullableText(ar.Description), ar.Status,
		ar.ConfigJSON, nullableText(ar.ApplicableRunType),
		newVersion, updatedAt, ar.UpdatedBy,
		ar.ID, ar.TenantID, currentVersion,
	)
	if err != nil {
		return fmt.Errorf("failed to update assurance rule: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return ErrConcurrencyConflict
	}

	ar.Version = newVersion
	ar.UpdatedAt = updatedAt
	return nil
}

func (r *assuranceRuleRepository) ListActive(ctx context.Context, tenantID string) ([]rule.AssuranceRule, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT rule_id, tenant_id, brand_id, name, description, rule_type, status,
		       config_json, applicable_run_type, version, created_at, updated_at
		FROM assurance.assurance_rules
		WHERE tenant_id = $1::uuid AND status = 'ACTIVE' AND deleted_at IS NULL
		ORDER BY name ASC
	`

	rows, err := db.Query(ctx, query, tenantID)
	if err != nil {
		return nil, fmt.Errorf("failed to list active rules: %w", err)
	}
	defer rows.Close()

	var rules []rule.AssuranceRule
	for rows.Next() {
		var ar rule.AssuranceRule
		var description, applicableRunType *string
		err := rows.Scan(
			&ar.ID, &ar.TenantID, &ar.BrandID, &ar.Name, &description, &ar.RuleType, &ar.Status,
			&ar.ConfigJSON, &applicableRunType, &ar.Version, &ar.CreatedAt, &ar.UpdatedAt,
		)
		if err != nil {
			return nil, err
		}
		ar.Description = derefString(description)
		ar.ApplicableRunType = derefString(applicableRunType)
		rules = append(rules, ar)
	}
	return rules, rows.Err()
}

func (r *assuranceRuleRepository) ListByTenant(ctx context.Context, tenantID string, limit int, cursor string) ([]rule.AssuranceRule, string, error) {
	db := GetQueryer(ctx, r.pool)
	if limit <= 0 || limit > 100 {
		limit = 50
	}

	query := `
		SELECT rule_id, tenant_id, brand_id, name, description, rule_type, status,
		       config_json, applicable_run_type, version, created_at, updated_at
		FROM assurance.assurance_rules
		WHERE tenant_id = $1::uuid AND deleted_at IS NULL
	`
	args := []any{tenantID}
	argIdx := 2

	if cursor != "" {
		query += fmt.Sprintf(" AND rule_id > $%d::uuid", argIdx)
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

	var rules []rule.AssuranceRule
	for rows.Next() {
		var ar rule.AssuranceRule
		var description, applicableRunType *string
		err := rows.Scan(
			&ar.ID, &ar.TenantID, &ar.BrandID, &ar.Name, &description, &ar.RuleType, &ar.Status,
			&ar.ConfigJSON, &applicableRunType, &ar.Version, &ar.CreatedAt, &ar.UpdatedAt,
		)
		if err != nil {
			return nil, "", err
		}
		ar.Description = derefString(description)
		ar.ApplicableRunType = derefString(applicableRunType)
		rules = append(rules, ar)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}

	var nextCursor string
	if len(rules) > limit {
		nextCursor = rules[limit-1].ID
		rules = rules[:limit]
	}
	return rules, nextCursor, nil
}

func (r *assuranceRuleRepository) ListByRunType(ctx context.Context, tenantID, runType string) ([]rule.AssuranceRule, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT rule_id, tenant_id, brand_id, name, description, rule_type, status,
		       config_json, applicable_run_type, version, created_at, updated_at
		FROM assurance.assurance_rules
		WHERE tenant_id = $1::uuid AND status = 'ACTIVE'
		      AND (applicable_run_type = $2 OR applicable_run_type IS NULL OR applicable_run_type = '')
		      AND deleted_at IS NULL
		ORDER BY name ASC
	`

	rows, err := db.Query(ctx, query, tenantID, runType)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var rules []rule.AssuranceRule
	for rows.Next() {
		var ar rule.AssuranceRule
		var description, applicableRunType *string
		err := rows.Scan(
			&ar.ID, &ar.TenantID, &ar.BrandID, &ar.Name, &description, &ar.RuleType, &ar.Status,
			&ar.ConfigJSON, &applicableRunType, &ar.Version, &ar.CreatedAt, &ar.UpdatedAt,
		)
		if err != nil {
			return nil, err
		}
		ar.Description = derefString(description)
		ar.ApplicableRunType = derefString(applicableRunType)
		rules = append(rules, ar)
	}
	return rules, rows.Err()
}
