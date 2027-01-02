package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	dom "zoikonex/usage-ingestion-mediation/internal/domain/lineusage"
)

type lineUsageRepository struct{ pool *pgxpool.Pool }

func NewLineUsageRepository(pool *pgxpool.Pool) dom.Repository {
	return &lineUsageRepository{pool: pool}
}

func (r *lineUsageRepository) Lock(ctx context.Context, tenantID, line string) (last *time.Time, err error) {
	db := GetQueryer(ctx, r.pool)
	if _, err := db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('usage.line:' || $1::text || ':' || $2::text, 0))`, tenantID, line); err != nil {
		return nil, fmt.Errorf("lock the line: %w", err)
	}
	if err := db.QueryRow(ctx, `SELECT MAX(read_at) FROM usage.line_buckets WHERE tenant_id = $1 AND line_reference = $2`, tenantID, line).Scan(&last); err != nil {
		return nil, fmt.Errorf("read the line's last count: %w", err)
	}
	return last, nil
}

func (r *lineUsageRepository) Add(ctx context.Context, x dom.Reading, b dom.Bucket, baseline bool) error {
	times, by, ok := b.Counted()
	if !ok {
		return fmt.Errorf("%w: unit %q", dom.ErrInvalid, b.Unit)
	}
	// A count below the last one began again at zero, so all of it is new.
	_, err := GetQueryer(ctx, r.pool).Exec(ctx, `
		WITH now AS (SELECT ROUND($5::text::numeric * $6::bigint / $7::bigint, 6) AS used),
		last AS (SELECT used FROM usage.line_buckets WHERE tenant_id = $1 AND line_reference = $2 AND bucket = $4),
		fresh AS (SELECT CASE WHEN $8 THEN 0 WHEN last.used <= now.used THEN now.used - last.used ELSE now.used END AS amount FROM now LEFT JOIN last ON TRUE),
		kept AS (INSERT INTO usage.line_buckets AS k (tenant_id, line_reference, brand_id, bucket, used, read_at)
			SELECT $1, $2, $3, $4, used, $9 FROM now
			ON CONFLICT (tenant_id, line_reference, bucket) DO UPDATE SET used = EXCLUDED.used, read_at = EXCLUDED.read_at, updated_at = NOW(), version = k.version + 1)
		INSERT INTO usage.line_usage_days AS d (tenant_id, line_reference, brand_id, day, category, internal, amount)
		SELECT $1, $2, $3, $10::date, $11, $12, amount FROM fresh
		ON CONFLICT (tenant_id, line_reference, day, category, internal) DO UPDATE SET amount = d.amount + EXCLUDED.amount, updated_at = NOW(), version = d.version + 1`,
		x.TenantID, x.Line, x.BrandID, b.Key(), b.Amount, times, by, baseline, x.ReadAt, x.Day(), b.Category, x.Internal)
	if err != nil {
		return fmt.Errorf("add line usage: %w", err)
	}
	return nil
}

func (r *lineUsageRepository) Months(ctx context.Context, tenantID, brandID string, from, to time.Time) ([]dom.Month, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `
		SELECT TO_CHAR(day, 'YYYY-MM'), category, internal, COUNT(DISTINCT line_reference), TRIM_SCALE(SUM(amount))::text
		  FROM usage.line_usage_days WHERE tenant_id = $1 AND brand_id = $2 AND day >= $3::date AND day < $4::date
		 GROUP BY 1, 2, 3 ORDER BY 1 DESC, 3, 2`, tenantID, brandID, from, to)
	if err != nil {
		return nil, fmt.Errorf("sum line usage: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (m dom.Month, err error) {
		err = row.Scan(&m.Month, &m.Category, &m.Internal, &m.Lines, &m.Amount)
		m.Unit = dom.Unit[m.Category]
		return m, err
	})
}
