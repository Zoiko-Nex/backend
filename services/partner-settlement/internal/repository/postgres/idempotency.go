package postgres

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type IdempotencyRepository struct {
	pool *pgxpool.Pool
}

func NewIdempotencyRepository(pool *pgxpool.Pool) *IdempotencyRepository {
	return &IdempotencyRepository{pool: pool}
}

func (r *IdempotencyRepository) Exists(ctx context.Context, key string) (bool, error) {
	var count int
	err := r.pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM settlement.idempotency WHERE idempotency_key = $1 AND expires_at > NOW()`,
		key,
	).Scan(&count)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

func (r *IdempotencyRepository) Set(ctx context.Context, key string, ttl time.Duration) error {
	_, err := r.pool.Exec(ctx,
		`INSERT INTO settlement.idempotency (idempotency_key, tenant_id, request_hash, response_json, status_code, expires_at)
		 VALUES ($1, '00000000-0000-0000-0000-000000000000', '', '{}'::jsonb, 0, NOW() + $2::interval)
		 ON CONFLICT (idempotency_key) DO NOTHING`,
		key, ttl.String(),
	)
	return err
}
