package postgres

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/identity-tenancy/internal/domain/audit"
)

type outboxRepository struct {
	pool *pgxpool.Pool
}

func NewOutboxRepository(pool *pgxpool.Pool) audit.OutboxRepository {
	return &outboxRepository{pool: pool}
}

func (r *outboxRepository) Create(ctx context.Context, msg *audit.Outbox) error {
	db := GetQueryer(ctx, r.pool)

	createdAt := msg.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}

	query := `
		INSERT INTO audit.outbox (id, aggregate_type, aggregate_id, event_type, payload_json, created_at, status)
		VALUES (COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()), $2, $3::uuid, $4, $5::jsonb, $6, COALESCE(NULLIF($7, ''), 'PENDING'))
		RETURNING id, created_at, status
	`

	var idStr string
	var returnCreatedAt time.Time
	var status string

	err := db.QueryRow(ctx, query,
		msg.ID,
		msg.AggregateType,
		msg.AggregateID,
		msg.EventType,
		msg.PayloadJSON,
		createdAt,
		msg.Status,
	).Scan(&idStr, &returnCreatedAt, &status)

	if err != nil {
		return err
	}

	msg.ID = idStr
	msg.CreatedAt = returnCreatedAt
	msg.Status = status
	return nil
}

func (r *outboxRepository) GetPending(ctx context.Context, limit int) ([]audit.Outbox, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT id, aggregate_type, aggregate_id, event_type, payload_json, created_at, status
		FROM audit.outbox
		WHERE status = 'PENDING'
		ORDER BY created_at ASC
		LIMIT $1
	`

	rows, err := db.Query(ctx, query, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var msgs []audit.Outbox
	for rows.Next() {
		var msg audit.Outbox
		var idUUID, aggregateIDUUID string
		err := rows.Scan(
			&idUUID,
			&msg.AggregateType,
			&aggregateIDUUID,
			&msg.EventType,
			&msg.PayloadJSON,
			&msg.CreatedAt,
			&msg.Status,
		)
		if err != nil {
			return nil, err
		}
		msg.ID = idUUID
		msg.AggregateID = aggregateIDUUID
		msgs = append(msgs, msg)
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	return msgs, nil
}

func (r *outboxRepository) MarkProcessed(ctx context.Context, id string) error {
	db := GetQueryer(ctx, r.pool)

	query := `
		UPDATE audit.outbox
		SET status = 'PROCESSED'
		WHERE id = $1::uuid
	`

	_, err := db.Exec(ctx, query, id)
	return err
}
