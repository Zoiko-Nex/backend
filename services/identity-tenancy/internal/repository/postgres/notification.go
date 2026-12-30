package postgres

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	dom "zoikonex/identity-tenancy/internal/domain/notification"
)

type notificationRepository struct {
	pool *pgxpool.Pool
	tx   TxManager
}

func NewNotificationRepository(pool *pgxpool.Pool) dom.Repository {
	return &notificationRepository{pool: pool, tx: NewTxManager(pool)}
}

func (r *notificationRepository) Read(ctx context.Context, tenantID, userID string, since time.Time) ([]string, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `
		SELECT item_key FROM identity.notification_reads
		WHERE tenant_id = $1::uuid AND user_id = $2::uuid AND read_at >= $3 ORDER BY read_at DESC LIMIT 5000`, tenantID, userID, since)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (r *notificationRepository) Mark(ctx context.Context, tenantID, userID string, keys []string, now, forget time.Time) error {
	return r.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		db := GetQueryer(ctx, r.pool)
		if _, err := db.Exec(ctx, `DELETE FROM identity.notification_reads
			WHERE tenant_id = $1::uuid AND user_id = $2::uuid AND read_at < $3`, tenantID, userID, forget); err != nil {
			return err
		}
		_, err := db.Exec(ctx, `
			INSERT INTO identity.notification_reads (tenant_id, user_id, item_key, read_at, created_by, updated_by, correlation_id)
			SELECT DISTINCT $1::uuid, $2::uuid, k, $4::timestamptz, $2::uuid::text, $2::uuid::text, NULLIF($5, '') FROM unnest($3::text[]) AS k
			ON CONFLICT (user_id, item_key) DO NOTHING`, tenantID, userID, keys, now, GetCorrelationID(ctx))
		return err
	})
}
