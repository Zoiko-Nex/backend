package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	dom "zoikonex/identity-tenancy/internal/domain/brandsetup"
)

type brandSetupRepository struct{ pool *pgxpool.Pool }

func NewBrandSetupRepository(pool *pgxpool.Pool) dom.Repository {
	return &brandSetupRepository{pool: pool}
}

func (r *brandSetupRepository) Lock(ctx context.Context, tenantID, brandID string) error {
	var id string
	err := GetQueryer(ctx, r.pool).QueryRow(ctx, `SELECT id::text FROM tenancy.brands WHERE tenant_id = $1::uuid AND id = $2::uuid FOR UPDATE`, tenantID, brandID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return dom.ErrBrandNotFound
	}
	return err
}

func (r *brandSetupRepository) List(ctx context.Context, tenantID, brandID string) ([]dom.Setup, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `
		SELECT setup_id::text, tenant_id::text, brand_id::text, version, status, content, reason, proposed_by, proposed_at, decided_by, decided_at, decision_note
		FROM tenancy.brand_setups WHERE tenant_id = $1::uuid AND brand_id = $2::uuid ORDER BY version DESC`, tenantID, brandID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[dom.Setup])
}

func (r *brandSetupRepository) Create(ctx context.Context, s *dom.Setup) error {
	_, err := GetQueryer(ctx, r.pool).Exec(ctx, `
		INSERT INTO tenancy.brand_setups (setup_id, tenant_id, brand_id, version, status, content, reason, proposed_by, proposed_at)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8, $9)`,
		s.ID, s.TenantID, s.BrandID, s.Version, s.Status, s.Content, s.Reason, s.ProposedBy, s.ProposedAt)
	return err
}

func (r *brandSetupRepository) Decide(ctx context.Context, s *dom.Setup) error {
	_, err := GetQueryer(ctx, r.pool).Exec(ctx, `UPDATE tenancy.brand_setups SET status = $3, decided_by = $4, decided_at = $5, decision_note = $6
		WHERE tenant_id = $1::uuid AND setup_id = $2::uuid`, s.TenantID, s.ID, s.Status, s.DecidedBy, s.DecidedAt, s.DecisionNote)
	return err
}

func (r *brandSetupRepository) Rule(ctx context.Context, tenantID string) (dom.Rule, error) {
	rule := dom.Rule{SecondPerson: true}
	err := GetQueryer(ctx, r.pool).QueryRow(ctx, `SELECT second_person_required, reason, updated_by, updated_at FROM tenancy.brand_setup_rules WHERE tenant_id = $1::uuid`, tenantID).
		Scan(&rule.SecondPerson, &rule.Reason, &rule.UpdatedBy, &rule.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return rule, nil
	}
	return rule, err
}

func (r *brandSetupRepository) PutRule(ctx context.Context, tenantID string, rule dom.Rule) error {
	_, err := GetQueryer(ctx, r.pool).Exec(ctx, `INSERT INTO tenancy.brand_setup_rules (tenant_id, second_person_required, reason, updated_by) VALUES ($1::uuid, $2, $3, $4)
		ON CONFLICT (tenant_id) DO UPDATE SET second_person_required = EXCLUDED.second_person_required, reason = EXCLUDED.reason, updated_by = EXCLUDED.updated_by, updated_at = NOW()`,
		tenantID, rule.SecondPerson, rule.Reason, rule.UpdatedBy)
	return err
}

func (r *brandSetupRepository) SellingRule(ctx context.Context, tenantID, brandID string) (dom.SellingRule, error) {
	var rule dom.SellingRule
	err := GetQueryer(ctx, r.pool).QueryRow(ctx, `
		SELECT COALESCE(s.setup_required, FALSE), COALESCE(s.reason, ''), COALESCE(s.updated_by, ''), COALESCE(s.updated_at, '0001-01-01 00:00:00+00')
		FROM tenancy.brands b LEFT JOIN tenancy.brand_selling_rules s ON s.brand_id = b.id AND s.tenant_id = b.tenant_id
		WHERE b.tenant_id = $1::uuid AND b.id = $2::uuid`, tenantID, brandID).
		Scan(&rule.SetupRequired, &rule.Reason, &rule.UpdatedBy, &rule.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return rule, dom.ErrBrandNotFound
	}
	return rule, err
}

func (r *brandSetupRepository) PutSellingRule(ctx context.Context, tenantID, brandID string, rule dom.SellingRule) error {
	_, err := GetQueryer(ctx, r.pool).Exec(ctx, `INSERT INTO tenancy.brand_selling_rules (tenant_id, brand_id, setup_required, reason, updated_by) VALUES ($1::uuid, $2::uuid, $3, $4, $5)
		ON CONFLICT (brand_id) DO UPDATE SET setup_required = EXCLUDED.setup_required, reason = EXCLUDED.reason, updated_by = EXCLUDED.updated_by, updated_at = NOW()`,
		tenantID, brandID, rule.SetupRequired, rule.Reason, rule.UpdatedBy)
	return err
}
