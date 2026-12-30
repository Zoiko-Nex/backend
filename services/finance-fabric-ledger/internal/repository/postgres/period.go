package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"zoikonex/finance-fabric-ledger/internal/domain/journal"
)

func (r *journalRepository) PeriodClosed(ctx context.Context, tenantID, period string) (bool, error) {
	return r.periodClosed(ctx, "pg_advisory_xact_lock_shared", tenantID, period)
}

// periodClosed locks first, in its own statement, so it reads what a transaction
// that held the lock has just recorded.
func (r *journalRepository) periodClosed(ctx context.Context, lock, tenantID, period string) (closed bool, err error) {
	db := GetQueryer(ctx, r.pool)
	if _, err = db.Exec(ctx, `SELECT `+lock+`(hashtextextended($1, 0))`, "accounting-period:"+tenantID+":"+period); err != nil {
		return false, fmt.Errorf("accounting period lock: %w", err)
	}
	err = db.QueryRow(ctx, `SELECT closed FROM finance.accounting_period_changes
		WHERE tenant_id = $1::uuid AND period = $2 ORDER BY change_no DESC LIMIT 1`, tenantID, period).Scan(&closed)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return closed, err
}

func (r *journalRepository) AddPeriodChange(ctx context.Context, c *journal.PeriodChange) (bool, error) {
	closed, err := r.periodClosed(ctx, "pg_advisory_xact_lock", c.TenantID, c.Period)
	if err != nil || closed == c.Closed {
		return false, err
	}
	err = GetQueryer(ctx, r.pool).QueryRow(ctx, `INSERT INTO finance.accounting_period_changes (tenant_id, period, closed, reason, changed_by)
		VALUES ($1::uuid, $2, $3, $4, $5) RETURNING change_id, created_at`,
		c.TenantID, c.Period, c.Closed, c.Reason, c.ChangedBy).Scan(&c.ID, &c.CreatedAt)
	return err == nil, err
}

func (r *journalRepository) ListPeriodChanges(ctx context.Context, tenantID, period string, limit, offset int) ([]journal.PeriodChange, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `SELECT change_id, tenant_id, period, closed, reason, changed_by, created_at
		FROM finance.accounting_period_changes WHERE tenant_id = $1::uuid AND ($2 = '' OR period = $2)
		ORDER BY change_no DESC LIMIT $3 OFFSET $4`, tenantID, period, limit, offset)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (c journal.PeriodChange, err error) {
		err = row.Scan(&c.ID, &c.TenantID, &c.Period, &c.Closed, &c.Reason, &c.ChangedBy, &c.CreatedAt)
		return c, err
	})
}
