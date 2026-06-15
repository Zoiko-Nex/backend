package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/fraud-risk/internal/domain/fraudrule"
)

type fraudRuleRepository struct {
	pool *pgxpool.Pool
}

func NewFraudRuleRepository(pool *pgxpool.Pool) fraudrule.FraudRuleRepository {
	return &fraudRuleRepository{pool: pool}
}

func (r *fraudRuleRepository) Create(ctx context.Context, rule *fraudrule.FraudRule) error {
	db := GetQueryer(ctx, r.pool)

	if rule.CreatedAt.IsZero() {
		rule.CreatedAt = time.Now().UTC()
	}
	if rule.UpdatedAt.IsZero() {
		rule.UpdatedAt = time.Now().UTC()
	}
	if rule.Status == "" {
		rule.Status = fraudrule.RuleStatusDraft
	}
	if rule.Version == 0 {
		rule.Version = 1
	}
	if rule.DataResidencyRegion == "" {
		rule.DataResidencyRegion = "us-east-1"
	}

	query := `
		INSERT INTO fraud.fraud_rules (
			rule_id, tenant_id, brand_id, data_residency_region,
			name, description, rule_type, status,
			config_json, output_score, output_type,
			correlation_id, evidence_id,
			version, created_at, created_by, updated_at, updated_by
		)
		VALUES (
			COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()),
			$2::uuid, $3::uuid, $4,
			$5, $6, $7, $8,
			$9::jsonb, $10, $11,
			$12, $13,
			$14, $15, $16, $17, $18
		)
		RETURNING rule_id, created_at, updated_at
	`

	err := db.QueryRow(ctx, query,
		rule.ID,                  // $1
		rule.TenantID,            // $2
		rule.BrandID,             // $3
		rule.DataResidencyRegion, // $4
		rule.Name,                // $5
		rule.Description,         // $6
		rule.RuleType,            // $7
		rule.Status,              // $8
		rule.ConfigJSON,          // $9
		rule.OutputScore,         // $10
		rule.OutputType,          // $11
		rule.CorrelationID,       // $12
		rule.EvidenceID,          // $13
		rule.Version,             // $14
		rule.CreatedAt,           // $15
		rule.CreatedBy,           // $16
		rule.UpdatedAt,           // $17
		rule.UpdatedBy,           // $18
	).Scan(&rule.ID, &rule.CreatedAt, &rule.UpdatedAt)

	if err != nil {
		return fmt.Errorf("failed to create fraud rule: %w", err)
	}

	return nil
}

func (r *fraudRuleRepository) GetByID(ctx context.Context, tenantID, id string) (*fraudrule.FraudRule, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT rule_id, tenant_id, brand_id, data_residency_region,
		       name, description, rule_type, status,
		       config_json, output_score, output_type,
		       correlation_id, evidence_id,
		       version, created_at, created_by, updated_at, updated_by,
		       deleted_at, deleted_by
		FROM fraud.fraud_rules
		WHERE rule_id = $1::uuid AND tenant_id = $2::uuid AND deleted_at IS NULL
	`

	var rule fraudrule.FraudRule
	var description, correlationID, evidenceID, createdBy, updatedBy, deletedBy *string

	err := db.QueryRow(ctx, query, id, tenantID).Scan(
		&rule.ID, &rule.TenantID, &rule.BrandID, &rule.DataResidencyRegion,
		&rule.Name, &description, &rule.RuleType, &rule.Status,
		&rule.ConfigJSON, &rule.OutputScore, &rule.OutputType,
		&correlationID, &evidenceID,
		&rule.Version, &rule.CreatedAt, &createdBy, &rule.UpdatedAt, &updatedBy,
		&rule.DeletedAt, &deletedBy,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get fraud rule by ID: %w", err)
	}

	rule.Description = derefString(description)
	rule.CorrelationID = derefString(correlationID)
	rule.EvidenceID = derefString(evidenceID)
	rule.CreatedBy = derefString(createdBy)
	rule.UpdatedBy = derefString(updatedBy)
	rule.DeletedBy = derefString(deletedBy)

	return &rule, nil
}

func (r *fraudRuleRepository) Update(ctx context.Context, rule *fraudrule.FraudRule) error {
	db := GetQueryer(ctx, r.pool)

	currentVersion := rule.Version
	newVersion := currentVersion + 1
	updatedAt := time.Now().UTC()

	query := `
		UPDATE fraud.fraud_rules
		SET name = $1, description = $2, rule_type = $3, status = $4,
		    config_json = $5::jsonb, output_score = $6, output_type = $7,
		    version = $8, updated_at = $9, updated_by = $10
		WHERE rule_id = $11::uuid AND tenant_id = $12::uuid AND version = $13
		      AND deleted_at IS NULL
	`

	cmd, err := db.Exec(ctx, query,
		rule.Name,        // $1
		rule.Description, // $2
		rule.RuleType,    // $3
		rule.Status,      // $4
		rule.ConfigJSON,  // $5
		rule.OutputScore, // $6
		rule.OutputType,  // $7
		newVersion,       // $8
		updatedAt,        // $9
		rule.UpdatedBy,   // $10
		rule.ID,          // $11
		rule.TenantID,    // $12
		currentVersion,   // $13
	)
	if err != nil {
		return fmt.Errorf("failed to update fraud rule: %w", err)
	}

	if cmd.RowsAffected() == 0 {
		return ErrConcurrencyConflict
	}

	rule.Version = newVersion
	rule.UpdatedAt = updatedAt
	return nil
}

func (r *fraudRuleRepository) ListActive(ctx context.Context, tenantID string) ([]fraudrule.FraudRule, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT rule_id, tenant_id, brand_id, data_residency_region,
		       name, description, rule_type, status,
		       config_json, output_score, output_type,
		       version, created_at, updated_at
		FROM fraud.fraud_rules
		WHERE tenant_id = $1::uuid AND status = 'ACTIVE' AND deleted_at IS NULL
		ORDER BY created_at ASC
	`

	rows, err := db.Query(ctx, query, tenantID)
	if err != nil {
		return nil, fmt.Errorf("failed to list active fraud rules: %w", err)
	}
	defer rows.Close()

	return scanRuleRows(rows)
}

func (r *fraudRuleRepository) ListByTenant(ctx context.Context, tenantID string, limit int, cursor string) ([]fraudrule.FraudRule, string, error) {
	db := GetQueryer(ctx, r.pool)

	if limit <= 0 || limit > 100 {
		limit = 50
	}

	query := `
		SELECT rule_id, tenant_id, brand_id, data_residency_region,
		       name, description, rule_type, status,
		       config_json, output_score, output_type,
		       version, created_at, updated_at
		FROM fraud.fraud_rules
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
		return nil, "", fmt.Errorf("failed to list fraud rules: %w", err)
	}
	defer rows.Close()

	rules, err := scanRuleRows(rows)
	if err != nil {
		return nil, "", err
	}

	var nextCursor string
	if len(rules) > limit {
		nextCursor = rules[limit-1].ID
		rules = rules[:limit]
	}

	return rules, nextCursor, nil
}

// ─── Helpers ────────────────────────────────────────────────────────────────

func scanRuleRows(rows pgx.Rows) ([]fraudrule.FraudRule, error) {
	var rules []fraudrule.FraudRule
	for rows.Next() {
		var rule fraudrule.FraudRule
		var description *string

		err := rows.Scan(
			&rule.ID, &rule.TenantID, &rule.BrandID, &rule.DataResidencyRegion,
			&rule.Name, &description, &rule.RuleType, &rule.Status,
			&rule.ConfigJSON, &rule.OutputScore, &rule.OutputType,
			&rule.Version, &rule.CreatedAt, &rule.UpdatedAt,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan fraud rule row: %w", err)
		}
		rule.Description = derefString(description)
		rules = append(rules, rule)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error during fraud rule row iteration: %w", err)
	}

	return rules, nil
}
