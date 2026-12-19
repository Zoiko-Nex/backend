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

// eventEnvelope is the ADR-010 standard event envelope stored in payload_json.
// Every field in this struct maps to a required or contextually-required field
// from ZN-ADR-010 §4.
type eventEnvelope struct {
	EventID          string          `json:"event_id"`
	EventName        string          `json:"event_name"`    // reporting.export.created.v1
	EventVersion     string          `json:"event_version"` // v1
	OccurredAt       time.Time       `json:"occurred_at"`
	ProducerService  string          `json:"producer_service"` // reporting-regulatory
	TenantID         string          `json:"tenant_id"`
	BrandID          string          `json:"brand_id"`
	JurisdictionCode string          `json:"jurisdiction_code,omitempty"`
	CorrelationID    string          `json:"correlation_id"`
	SchemaVersion    string          `json:"schema_version"` // v1
	AggregateType    string          `json:"aggregate_type"`
	AggregateID      string          `json:"aggregate_id"`
	Payload          json.RawMessage `json:"payload"`
}

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func (r *OutboxRepository) Create(ctx context.Context, entry outbox.OutboxEntry) error {
	id := entry.ID
	if id == "" {
		id = newUUID()
	}

	envelope := eventEnvelope{
		EventID:         newUUID(),
		EventName:       entry.EventType, // already in reporting.export.action.v1 format
		EventVersion:    "v1",
		OccurredAt:      time.Now().UTC(),
		ProducerService: "reporting-regulatory",
		TenantID:        GetTenantID(ctx),
		BrandID:         GetBrandID(ctx),
		CorrelationID:   GetCorrelationID(ctx),
		SchemaVersion:   "v1",
		AggregateType:   entry.AggregateType,
		AggregateID:     entry.AggregateID,
		Payload:         entry.Payload,
	}

	payload, err := json.Marshal(envelope)
	if err != nil {
		return fmt.Errorf("marshal outbox envelope: %w", err)
	}

	qr := GetQueryer(ctx, r.pool)
	_, err = qr.Exec(ctx,
		`INSERT INTO reporting.outbox
		 (id, aggregate_type, aggregate_id, event_type, payload_json, status, schema_version, created_at)
		 VALUES ($1, $2, $3, $4, $5, 'PENDING', 'v1', NOW())`,
		id, entry.AggregateType, entry.AggregateID, entry.EventType, payload,
	)
	return err
}

func (r *OutboxRepository) GetPending(ctx context.Context, limit int) ([]outbox.OutboxEntry, error) {
	rows, err := r.pool.Query(ctx,
		`SELECT id, aggregate_type, aggregate_id, event_type, payload_json, status, created_at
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
		`UPDATE reporting.outbox SET status = 'PROCESSED', processed_at = NOW() WHERE id = $1`, id,
	)
	return err
}

// MarkFailed increments retry_count and records the error. After maxRetries it
// sets status=FAILED so the relay stops retrying (ADR-010 §2).
func (r *OutboxRepository) MarkFailed(ctx context.Context, id, lastError string, maxRetries int) error {
	_, err := r.pool.Exec(ctx,
		`UPDATE reporting.outbox
		 SET retry_count = retry_count + 1,
		     last_error  = $2,
		     status      = CASE WHEN retry_count + 1 >= $3 THEN 'FAILED' ELSE status END
		 WHERE id = $1`,
		id, lastError, maxRetries,
	)
	return err
}
