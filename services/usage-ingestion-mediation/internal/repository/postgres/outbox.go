package postgres

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/usage-ingestion-mediation/internal/domain/outbox"
)

type outboxRepository struct{ pool *pgxpool.Pool }

func NewOutboxRepository(pool *pgxpool.Pool) outbox.Repository {
	return &outboxRepository{pool: pool}
}

func (r *outboxRepository) Create(ctx context.Context, e *outbox.OutboxEntry) error {
	db := GetQueryer(ctx, r.pool)
	_, err := db.Exec(ctx, `
		INSERT INTO usage.outbox (
			aggregate_type, aggregate_id, event_type, payload_json,
			status, schema_version, tenant_id, brand_id
		) VALUES ($1, $2::uuid, $3, $4, 'PENDING', $5, $6::uuid, NULLIF($7, '')::uuid)`,
		e.AggregateType, e.AggregateID, e.EventType, e.PayloadJSON,
		e.SchemaVersion, e.TenantID, e.BrandID,
	)
	return err
}

func (r *outboxRepository) GetPending(ctx context.Context, limit int) ([]outbox.OutboxEntry, error) {
	rows, err := r.pool.Query(ctx,
		`SELECT id, aggregate_type, aggregate_id, event_type, payload_json, status, schema_version, tenant_id, brand_id, created_at
		 FROM usage.outbox WHERE status = 'PENDING' ORDER BY created_at ASC LIMIT $1`,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var entries []outbox.OutboxEntry
	for rows.Next() {
		var e outbox.OutboxEntry
		if err := rows.Scan(&e.ID, &e.AggregateType, &e.AggregateID, &e.EventType, &e.PayloadJSON,
			&e.Status, &e.SchemaVersion, &e.TenantID, &e.BrandID, &e.CreatedAt); err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

func (r *outboxRepository) MarkProcessed(ctx context.Context, id string) error {
	_, err := r.pool.Exec(ctx,
		`UPDATE usage.outbox SET status = 'PROCESSED', processed_at = NOW() WHERE id = $1::uuid AND status = 'PENDING'`,
		id,
	)
	return err
}
