package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/product-catalogue-commercial/internal/domain/product"
)

type allowanceRepository struct{ pool *pgxpool.Pool }

// NewAllowanceRepository keeps what plans include (migration 000005).
func NewAllowanceRepository(pool *pgxpool.Pool) product.AllowanceRepository {
	return &allowanceRepository{pool: pool}
}

func (r *allowanceRepository) Allowances(ctx context.Context, tenantID, productID string) (product.AllowanceRecord, error) {
	out := product.AllowanceRecord{Allowances: []product.Allowance{}}
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `
		SELECT service, unlimited, COALESCE(amount, 0), COALESCE(unit, ''), COALESCE(after_limit, ''), created_by, created_at
		FROM catalogue.product_allowances WHERE tenant_id = $1::uuid AND product_id = $2::uuid
		ORDER BY array_position(ARRAY['DATA','HOTSPOT','CALLS','TEXTS'], service::text)`, tenantID, productID)
	if err != nil {
		return out, fmt.Errorf("allowances: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var a product.Allowance
		if err := rows.Scan(&a.Service, &a.Unlimited, &a.Amount, &a.Unit, &a.AfterLimit, &out.RecordedBy, &out.RecordedAt); err != nil {
			return out, fmt.Errorf("allowances: %w", err)
		}
		out.Allowances = append(out.Allowances, a)
	}
	return out, rows.Err()
}

func (r *allowanceRepository) ReplaceAllowances(ctx context.Context, p *product.Product, list []product.Allowance, actor string) error {
	db := GetQueryer(ctx, r.pool)
	if _, err := db.Exec(ctx, `DELETE FROM catalogue.product_allowances WHERE tenant_id = $1::uuid AND product_id = $2::uuid`, p.TenantID, p.ProductID); err != nil {
		return fmt.Errorf("allowances: %w", err)
	}
	for _, a := range list {
		if _, err := db.Exec(ctx, `
			INSERT INTO catalogue.product_allowances (product_id, service, tenant_id, unlimited, amount, unit, after_limit, correlation_id, created_by)
			VALUES ($1::uuid, $2, $3::uuid, $4, NULLIF($5::bigint, 0), NULLIF($6, ''), NULLIF($7, ''), NULLIF($8, ''), $9)`,
			p.ProductID, a.Service, p.TenantID, a.Unlimited, a.Amount, a.Unit, a.AfterLimit, GetCorrelationID(ctx), actor); err != nil {
			return fmt.Errorf("allowances: %w", err)
		}
	}
	return nil
}
