package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/order-management-provisioning/internal/domain/lineusage"
)

type lineUsageRepository struct{ pool *pgxpool.Pool }

func NewLineUsageRepository(pool *pgxpool.Pool) lineusage.Repository {
	return &lineUsageRepository{pool: pool}
}

const usageDue = `s.status = 'ACTIVATED' AND s.deleted_at IS NULL AND s.msisdn <> '' AND (s.usage_read_on IS NULL OR s.usage_read_on < $1::date)`

func (r *lineUsageRepository) Brands(ctx context.Context, day time.Time) ([]lineusage.Brand, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `SELECT DISTINCT s.tenant_id::text, s.brand_id::text FROM ordering.sim_records s WHERE `+usageDue+` ORDER BY 1, 2`, day)
	if err != nil {
		return nil, fmt.Errorf("list brands with usage to read: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[lineusage.Brand])
}

func (r *lineUsageRepository) Take(ctx context.Context, b lineusage.Brand, day time.Time) (*lineusage.Due, error) {
	d := lineusage.Due{}
	d.TenantID, d.BrandID = b.TenantID, b.BrandID
	err := GetQueryer(ctx, r.pool).QueryRow(ctx, `
		UPDATE ordering.sim_records s SET usage_read_on = $1::date
		 WHERE s.sim_id = (SELECT s.sim_id FROM ordering.sim_records s WHERE `+usageDue+` AND s.tenant_id = $2::uuid AND s.brand_id = $3::uuid
		                    ORDER BY s.sim_id LIMIT 1 FOR UPDATE SKIP LOCKED)
		RETURNING s.sim_id::text, s.msisdn, s.iccid, s.status, `+internalLine, day, b.TenantID, b.BrandID).
		Scan(&d.SIMID, &d.MSISDN, &d.ICCID, &d.Status, &d.Internal)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("take a line to read: %w", err)
	}
	return &d, nil
}
