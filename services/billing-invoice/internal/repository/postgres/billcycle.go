package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/billing"
)

const billCycleSelectColumns = `
	bill_cycle_id, tenant_id, brand_id, data_residency_region, jurisdiction_code,
	account_id, customer_id, cycle_type, cycle_start_at, cycle_end_at, status,
	version, correlation_id, created_at, updated_at`

func scanBillCycle(row rowScanner) (*billing.BillCycle, error) {
	var c billing.BillCycle
	if err := row.Scan(
		&c.BillCycleID, &c.TenantID, &c.BrandID, &c.DataResidencyRegion, &c.JurisdictionCode,
		&c.AccountID, &c.CustomerID, &c.CycleType, &c.CycleStartAt, &c.CycleEndAt, &c.Status,
		&c.Version, &c.CorrelationID, &c.CreatedAt, &c.UpdatedAt,
	); err != nil {
		return nil, err
	}
	return &c, nil
}

func (r *invoiceRepository) CreateBillCycle(ctx context.Context, c *billing.BillCycle) error {
	queryer := GetQueryer(ctx, r.pool)
	_, err := queryer.Exec(ctx, `
		INSERT INTO billing.bill_cycles (
			bill_cycle_id, tenant_id, brand_id, data_residency_region, jurisdiction_code,
			account_id, customer_id, cycle_type, cycle_start_at, cycle_end_at, status,
			version, correlation_id, created_at, updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,NOW(),NOW())
	`,
		c.BillCycleID, c.TenantID, c.BrandID, c.DataResidencyRegion, c.JurisdictionCode,
		c.AccountID, c.CustomerID, c.CycleType, c.CycleStartAt, c.CycleEndAt, c.Status,
		c.Version, nullString(c.CorrelationID),
	)
	if err != nil {
		return fmt.Errorf("postgres.CreateBillCycle: %w", err)
	}
	return nil
}

func (r *invoiceRepository) UpdateBillCycle(ctx context.Context, c *billing.BillCycle) error {
	queryer := GetQueryer(ctx, r.pool)
	res, err := queryer.Exec(ctx, `
		UPDATE billing.bill_cycles
		SET status = $3, version = version + 1, updated_at = NOW()
		WHERE tenant_id = $1 AND bill_cycle_id = $2 AND version = $4
	`, c.TenantID, c.BillCycleID, c.Status, c.Version-1)
	if err != nil {
		return fmt.Errorf("postgres.UpdateBillCycle: %w", err)
	}
	if res.RowsAffected() == 0 {
		return billing.ErrVersionConflict
	}
	return nil
}

func (r *invoiceRepository) GetBillCycle(ctx context.Context, tenantID, billCycleID string) (*billing.BillCycle, error) {
	queryer := GetQueryer(ctx, r.pool)
	row := queryer.QueryRow(ctx, `SELECT `+billCycleSelectColumns+`
		FROM billing.bill_cycles WHERE tenant_id = $1 AND bill_cycle_id = $2`, tenantID, billCycleID)
	c, err := scanBillCycle(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || err.Error() == "no rows in result set" {
			return nil, nil
		}
		return nil, fmt.Errorf("postgres.GetBillCycle: %w", err)
	}
	return c, nil
}

func (r *invoiceRepository) ListBillCycles(ctx context.Context, tenantID, accountID string, limit, offset int) ([]*billing.BillCycle, error) {
	queryer := GetQueryer(ctx, r.pool)
	rows, err := queryer.Query(ctx, `SELECT `+billCycleSelectColumns+`
		FROM billing.bill_cycles
		WHERE tenant_id = $1 AND ($2 = '' OR account_id = $2::uuid)
		ORDER BY cycle_end_at DESC
		LIMIT $3 OFFSET $4`, tenantID, accountID, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("postgres.ListBillCycles: %w", err)
	}
	defer rows.Close()

	var cycles []*billing.BillCycle
	for rows.Next() {
		c, err := scanBillCycle(rows)
		if err != nil {
			return nil, fmt.Errorf("postgres.ListBillCycles scan: %w", err)
		}
		cycles = append(cycles, c)
	}
	return cycles, rows.Err()
}
