package postgres

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/reporting-regulatory/internal/domain/outbox"
)

type OutboxRepository struct {
	pool *pgxpool.Pool
}

func NewOutboxRepository(pool *pgxpool.Pool) *OutboxRepository {
	return &OutboxRepository{pool: pool}
}

type eventEnvelope struct {
	EventType     string          `json:"event_type"`
	AggregateType string          `json:"aggregate_type"`
	AggregateID   string          `json:"aggregate_id"`
	OccurredAt    time.Time       `json:"occurred_at"`
	TenantID      string          `json:"tenant_id"`
	CorrelationID string          `json:"correlation_id"`
	Payload       json.RawMessage `json:"payload"`
}

func newOutboxID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func (r *OutboxRepository) Create(ctx context.Context, entry outbox.OutboxEntry) error {
	id := entry.ID
	if id == "" {
		id = newOutboxID()
	}
	envelope := eventEnvelope{
		EventType:     entry.EventType,
		AggregateType: entry.AggregateType,
		AggregateID:   entry.AggregateID,
		OccurredAt:    time.Now().UTC(),
		TenantID:      GetTenantID(ctx),
		CorrelationID: GetCorrelationID(ctx),
		Payload:       entry.Payload,
	}
	payload, err := json.Marshal(envelope)
	if err != nil {
		return fmt.Errorf("marshal outbox envelope: %w", err)
	}
	qr := GetQueryer(ctx, r.pool)
	_, err = qr.Exec(ctx,
		`INSERT INTO reporting.outbox (id, aggregate_type, aggregate_id, event_type, payload, status, created_at)
		 VALUES ($1, $2, $3, $4, $5, 'PENDING', NOW())`,
		id, entry.AggregateType, entry.AggregateID, entry.EventType, payload,
	)
	return err
}

func (r *OutboxRepository) GetPending(ctx context.Context, limit int) ([]outbox.OutboxEntry, error) {
	rows, err := r.pool.Query(ctx,
		`SELECT id, aggregate_type, aggregate_id, event_type, payload, status, created_at
		 FROM reporting.outbox WHERE status = 'PENDING' ORDER BY created_at ASC LIMIT $1`,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var entries []outbox.OutboxEntry
	for rows.Next() {
		var e outbox.OutboxEntry
		if err := rows.Scan(&e.ID, &e.AggregateType, &e.AggregateID, &e.EventType, &e.Payload, &e.Status, &e.CreatedAt); err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

func (r *OutboxRepository) MarkProcessed(ctx context.Context, id string) error {
	_, err := r.pool.Exec(ctx,
		`UPDATE reporting.outbox SET status = 'PROCESSED' WHERE id = $1`, id,
	)
	return err
}
