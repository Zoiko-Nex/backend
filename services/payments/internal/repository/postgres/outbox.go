package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/payments/internal/domain/outbox"
)

type outboxRepository struct {
	pool *pgxpool.Pool
}

func NewOutboxRepository(pool *pgxpool.Pool) outbox.Repository {
	return &outboxRepository{pool: pool}
}

// EventEnvelope is the standard ZoikoNex event wrapper (ZN-ADR-010 /
// platform-interface-control §6.2).
type EventEnvelope struct {
	EventName     string `json:"event_name"`
	EventID       string `json:"event_id"`
	OccurredAt    string `json:"occurred_at"`
	TenantID      string `json:"tenant_id"`
	CorrelationID string `json:"correlation_id,omitempty"`
	SchemaVersion string `json:"schema_version"`
	Payload       any    `json:"payload"`
}

// WrapEvent serializes a payload into the standard envelope for the outbox.
func WrapEvent(eventName, tenantID, correlationID string, payload any) (string, error) {
	env := EventEnvelope{
		EventName:     eventName,
		EventID:       generateUUID(),
		OccurredAt:    time.Now().UTC().Format(time.RFC3339Nano),
		TenantID:      tenantID,
		CorrelationID: correlationID,
		SchemaVersion: "v1",
		Payload:       payload,
	}
	b, err := json.Marshal(env)
	if err != nil {
		return "", fmt.Errorf("failed to marshal event envelope: %w", err)
	}
	return string(b), nil
}

func (r *outboxRepository) Create(ctx context.Context, msg *outbox.Outbox) error {
	db := GetQueryer(ctx, r.pool)

	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = time.Now().UTC()
	}
	if msg.Status == "" {
		msg.Status = "PENDING"
	}

	query := `
		INSERT INTO payments.outbox (
			id, aggregate_type, aggregate_id, event_type, payload_json,
			status, tenant_id, brand_id, schema_version, created_at
		)
		VALUES (
			COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()),
			$2, $3::uuid, $4, $5::jsonb,
			$6, NULLIF($7, '')::uuid, NULLIF($8, '')::uuid, 'v1', $9
		)
		RETURNING id, created_at
	`

	tenantID := GetTenantID(ctx)
	brandID := GetBrandID(ctx)

	err := db.QueryRow(ctx, query,
		msg.ID, msg.AggregateType, msg.AggregateID, msg.EventType, msg.PayloadJSON,
		msg.Status, tenantID, brandID, msg.CreatedAt,
	).Scan(&msg.ID, &msg.CreatedAt)
	if err != nil {
		return fmt.Errorf("failed to create outbox entry: %w", err)
	}
	return nil
}

func (r *outboxRepository) GetPending(ctx context.Context, limit int) ([]outbox.Outbox, error) {
	db := GetQueryer(ctx, r.pool)
	query := `SELECT id, aggregate_type, aggregate_id, event_type, payload_json, status, created_at
	          FROM payments.outbox WHERE status = 'PENDING' ORDER BY created_at ASC LIMIT $1`
	rows, err := db.Query(ctx, query, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var entries []outbox.Outbox
	for rows.Next() {
		var o outbox.Outbox
		if err := rows.Scan(&o.ID, &o.AggregateType, &o.AggregateID, &o.EventType, &o.PayloadJSON, &o.Status, &o.CreatedAt); err != nil {
			return nil, err
		}
		entries = append(entries, o)
	}
	return entries, rows.Err()
}

func (r *outboxRepository) MarkProcessed(ctx context.Context, id string) error {
	db := GetQueryer(ctx, r.pool)
	_, err := db.Exec(ctx, `UPDATE payments.outbox SET status = 'PROCESSED', processed_at = NOW() WHERE id = $1::uuid AND status = 'PENDING'`, id)
	return err
}
