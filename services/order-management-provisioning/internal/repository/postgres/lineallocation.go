package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/order-management-provisioning/internal/domain/lineallocation"
)

type lineAllocationRepository struct{ pool *pgxpool.Pool }

// NewLineAllocationRepository keeps which lines are internal (migration 000020).
func NewLineAllocationRepository(pool *pgxpool.Pool) lineallocation.Repository {
	return &lineAllocationRepository{pool: pool}
}

// internalLine is true for a SIM record s whose line is internal.
const internalLine = `EXISTS (SELECT 1 FROM ordering.line_allocations la WHERE la.tenant_id = s.tenant_id AND la.sim_id = s.sim_id AND la.deleted_at IS NULL)`

func (r *lineAllocationRepository) List(ctx context.Context, tenantID, brandID string) ([]lineallocation.Line, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `
		SELECT s.sim_id::text, s.msisdn, s.iccid, s.status, COALESCE(s.assigned_customer_id::text, ''), COALESCE(s.assigned_account_id::text, ''),
		       COALESCE(a.plan_reference, d.plan_reference, ''), l.use_code, l.company, l.cost_center, l.assigned_user, l.reason, l.updated_by, l.updated_at
		  FROM ordering.line_allocations l
		  JOIN ordering.sim_records s ON s.tenant_id = l.tenant_id AND s.sim_id = l.sim_id AND s.deleted_at IS NULL
		  LEFT JOIN ordering.order_activations a ON a.tenant_id = l.tenant_id AND a.sim_id = l.sim_id AND a.status = 'ACTIVE'
		  LEFT JOIN ordering.adopted_lines d ON d.tenant_id = l.tenant_id AND d.sim_id = l.sim_id AND d.status = 'ACTIVE'
		 WHERE l.tenant_id = $1::uuid AND l.brand_id = $2::uuid AND l.deleted_at IS NULL ORDER BY s.msisdn, s.sim_id`, tenantID, brandID)
	if err != nil {
		return nil, fmt.Errorf("read internal lines: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (l lineallocation.Line, err error) {
		return l, row.Scan(&l.SIMID, &l.MSISDN, &l.ICCID, &l.Status, &l.CustomerID, &l.AccountID, &l.PlanReference, &l.Use, &l.Company,
			&l.CostCenter, &l.AssignedUser, &l.Reason, &l.UpdatedBy, &l.UpdatedAt)
	})
}

func scanAllocationChange(row pgx.CollectableRow) (c lineallocation.Changed, err error) {
	return c, row.Scan(&c.SIMID, &c.Use, &c.At)
}

func (r *lineAllocationRepository) Apply(ctx context.Context, tenantID, brandID string, c lineallocation.Change, evidenceID, actor string) ([]lineallocation.Changed, error) {
	sql := `
		INSERT INTO ordering.line_allocations AS l (tenant_id, sim_id, brand_id, use_code, company, cost_center, assigned_user, reason,
			jurisdiction_code, data_residency_region, evidence_id, correlation_id, created_by, updated_by)
		SELECT s.tenant_id, s.sim_id, s.brand_id, COALESCE($4, 'INT-UNASSIGNED'), COALESCE($5, ''), COALESCE($6, ''), COALESCE($7, ''), $8,
		       s.jurisdiction_code, s.data_residency_region, $9, $11, $10, $10
		  FROM ordering.sim_records s
		 WHERE s.tenant_id = $1::uuid AND s.brand_id = $2::uuid AND s.sim_id = ANY($3::text[]::uuid[]) AND s.status IN ('ACTIVATED','SUSPENDED') AND s.deleted_at IS NULL
		ON CONFLICT (tenant_id, sim_id) DO UPDATE SET
			use_code = CASE WHEN l.deleted_at IS NULL THEN COALESCE($4, l.use_code) ELSE EXCLUDED.use_code END,
			company = CASE WHEN l.deleted_at IS NULL THEN COALESCE($5, l.company) ELSE EXCLUDED.company END,
			cost_center = CASE WHEN l.deleted_at IS NULL THEN COALESCE($6, l.cost_center) ELSE EXCLUDED.cost_center END,
			assigned_user = CASE WHEN l.deleted_at IS NULL THEN COALESCE($7, l.assigned_user) ELSE EXCLUDED.assigned_user END,
			reason = EXCLUDED.reason, evidence_id = EXCLUDED.evidence_id, correlation_id = EXCLUDED.correlation_id, deleted_at = NULL, deleted_by = NULL,
			updated_by = EXCLUDED.updated_by, updated_at = clock_timestamp(), version = l.version + 1
		RETURNING sim_id::text, use_code, updated_at`
	args := []any{tenantID, brandID, c.SIMIDs, c.Use, c.Company, c.CostCenter, c.AssignedUser, c.Reason, evidenceID, actor, GetCorrelationID(ctx)}
	if c.Remove {
		sql = `UPDATE ordering.line_allocations SET deleted_at = NOW(), deleted_by = $6, reason = $4, evidence_id = $5, correlation_id = $7, updated_by = $6,
				updated_at = clock_timestamp(), version = version + 1
			WHERE tenant_id = $1::uuid AND brand_id = $2::uuid AND sim_id = ANY($3::text[]::uuid[]) AND deleted_at IS NULL RETURNING sim_id::text, '', updated_at`
		args = []any{tenantID, brandID, c.SIMIDs, c.Reason, evidenceID, actor, GetCorrelationID(ctx)}
	}
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("write line allocations: %w", err)
	}
	out, err := pgx.CollectRows(rows, scanAllocationChange)
	if err != nil {
		return nil, fmt.Errorf("write line allocations: %w", err)
	}
	if len(out) != len(c.SIMIDs) {
		return nil, lineallocation.ErrNotFound
	}
	return out, nil
}

func (r *lineAllocationRepository) Move(ctx context.Context, tenantID, simID, newSIMID, actor string) (*lineallocation.Changed, error) {
	// What was once said about the new SIM, and taken back, gives way.
	if _, err := GetQueryer(ctx, r.pool).Exec(ctx, `DELETE FROM ordering.line_allocations WHERE tenant_id = $1::uuid AND sim_id = $2::uuid
		AND deleted_at IS NOT NULL`, tenantID, newSIMID); err != nil {
		return nil, fmt.Errorf("move the line's allocation: %w", err)
	}
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `UPDATE ordering.line_allocations SET sim_id = $3::uuid, updated_by = $4,
			updated_at = clock_timestamp(), version = version + 1
		WHERE tenant_id = $1::uuid AND sim_id = $2::uuid AND deleted_at IS NULL RETURNING sim_id::text, use_code, updated_at`, tenantID, simID, newSIMID, actor)
	if err != nil {
		return nil, fmt.Errorf("move the line's allocation: %w", err)
	}
	c, err := pgx.CollectExactlyOneRow(rows, scanAllocationChange)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("move the line's allocation: %w", err)
	}
	return &c, nil
}
