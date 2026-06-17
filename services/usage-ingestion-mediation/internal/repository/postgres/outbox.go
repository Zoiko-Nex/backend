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
		) VALUES ($1, $2::uuid, $3, $4, 'PENDING', $5, $6::uuid, $7::uuid)`,
		e.AggregateType, e.AggregateID, e.EventType, e.PayloadJSON,
		e.SchemaVersion, e.TenantID, e.BrandID,
	)
	return err
}
