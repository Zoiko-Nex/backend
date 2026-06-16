package postgres

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/revenue-assurance/internal/domain/reconciliation"
)

type outboxRepository struct {
	pool *pgxpool.Pool
}

func NewOutboxRepository(pool *pgxpool.Pool) reconciliation.OutboxRepository {
	return &outboxRepository{pool: pool}
}

// EventEnvelope follows the ZoikoNex event standard (Appendix A).
type EventEnvelope struct {
	EventName     string `json:"event_name"`
	EventID       string `json:"event_id"`
	OccurredAt    string `json:"occurred_at"`
	TenantID      string `json:"tenant_id"`
	CorrelationID string `json:"correlation_id,omitempty"`
	Payload       any    `json:"payload"`
}

// WrapEvent wraps a raw domain event into the standard event envelope.
func WrapEvent(eventName, tenantID, correlationID string, payload any) (string, error) {
	env := EventEnvelope{
		EventName:     eventName,
		EventID:       generateUUID(),
		OccurredAt:    time.Now().UTC().Format(time.RFC3339Nano),
		TenantID:      tenantID,
		CorrelationID: correlationID,
		Payload:       payload,
	}
	b, err := json.Marshal(env)
	if err != nil {
		return "", fmt.Errorf("failed to marshal event envelope: %w", err)
	}
	return string(b), nil
}

func (r *outboxRepository) Create(ctx context.Context, msg *reconciliation.Outbox) error {
	db := GetQueryer(ctx, r.pool)

	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = time.Now().UTC()
	}
	if msg.Status == "" {
		msg.Status = "PENDING"
	}

	query := `
		INSERT INTO assurance.outbox (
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

func (r *outboxRepository) GetPending(ctx context.Context, limit int) ([]reconciliation.Outbox, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT id, aggregate_type, aggregate_id, event_type, payload_json, status, created_at
		FROM assurance.outbox
		WHERE status = 'PENDING'
		ORDER BY created_at ASC
		LIMIT $1
	`

	rows, err := db.Query(ctx, query, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to get pending outbox entries: %w", err)
	}
	defer rows.Close()

	var entries []reconciliation.Outbox
	for rows.Next() {
		var o reconciliation.Outbox
		if err := rows.Scan(&o.ID, &o.AggregateType, &o.AggregateID, &o.EventType, &o.PayloadJSON, &o.Status, &o.CreatedAt); err != nil {
			return nil, err
		}
		entries = append(entries, o)
	}
	return entries, rows.Err()
}

func (r *outboxRepository) MarkProcessed(ctx context.Context, id string) error {
	db := GetQueryer(ctx, r.pool)

	query := `UPDATE assurance.outbox SET status = 'PROCESSED', processed_at = NOW() WHERE id = $1::uuid AND status = 'PENDING'`
	_, err := db.Exec(ctx, query, id)
	if err != nil {
		return fmt.Errorf("failed to mark outbox entry as processed: %w", err)
	}
	return nil
}

func generateUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}
