package postgres

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/integration-ecosystem/internal/domain/outbox"
)

type outboxRepository struct {
	pool *pgxpool.Pool
}

func NewOutboxRepository(pool *pgxpool.Pool) outbox.OutboxRepository {
	return &outboxRepository{pool: pool}
}

// EventEnvelope wraps every domain event before it is stored in the outbox.
// Format follows the platform-wide contract defined in ZN-DOC-014 (v2.3).
type EventEnvelope struct {
	EventName     string          `json:"event_name"`
	EventID       string          `json:"event_id"`
	OccurredAt    string          `json:"occurred_at"`
	TenantID      string          `json:"tenant_id"`
	CorrelationID string          `json:"correlation_id"`
	Payload       json.RawMessage `json:"payload"`
}

func mapEventName(eventType string) string {
	switch eventType {
	case "ConnectorRegistered":
		return "integration.connector.registered.v1"
	case "ConnectorActivated":
		return "integration.connector.activated.v1"
	case "ConnectorSuspended":
		return "integration.connector.suspended.v1"
	case "ConnectorRetired":
		return "integration.connector.retired.v1"
	case "DLQRecordEnqueued":
		return "integration.dlq.record.enqueued.v1"
	case "DLQRecordReprocessed":
		return "integration.dlq.record.reprocessed.v1"
	case "DLQRecordWrittenOff":
		return "integration.dlq.record.written_off.v1"
	default:
		return "integration.unknown.event.v1"
	}
}

func newOutboxUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func (r *outboxRepository) Create(ctx context.Context, msg *outbox.Outbox) error {
	db := GetQueryer(ctx, r.pool)

	createdAt := msg.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}

	eventID := msg.ID
	if eventID == "" {
		eventID = newOutboxUUID()
		msg.ID = eventID
	}

	tenantID := GetTenantID(ctx)
	if tenantID == "" && msg.AggregateType == "Connector" {
		tenantID = msg.AggregateID
	}
	if tenantID == "" {
		tenantID = "00000000-0000-0000-0000-000000000000"
	}

	correlationID := GetCorrelationID(ctx)
	if correlationID == "" {
		correlationID = "00000000-0000-0000-0000-000000000000"
	}

	mappedName := mapEventName(msg.EventType)
	envelope := EventEnvelope{
		EventName:     mappedName,
		EventID:       eventID,
		OccurredAt:    createdAt.Format(time.RFC3339),
		TenantID:      tenantID,
		CorrelationID: correlationID,
		Payload:       json.RawMessage(msg.PayloadJSON),
	}

	envelopeJSON, err := json.Marshal(envelope)
	if err != nil {
		return err
	}

	msg.PayloadJSON = string(envelopeJSON)
	msg.EventType = mappedName

	query := `
		INSERT INTO integration.outbox (id, aggregate_type, aggregate_id, event_type, payload_json, created_at, status)
		VALUES ($1::uuid, $2, $3::uuid, $4, $5::jsonb, $6, COALESCE(NULLIF($7, ''), 'PENDING'))
		RETURNING id, created_at, status
	`

	var idStr string
	var returnCreatedAt time.Time
	var status string

	err = db.QueryRow(ctx, query,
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

func (r *outboxRepository) GetPending(ctx context.Context, limit int) ([]outbox.Outbox, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT id, aggregate_type, aggregate_id, event_type, payload_json, created_at, status
		FROM integration.outbox
		WHERE status = 'PENDING'
		ORDER BY created_at ASC
		LIMIT $1
	`

	rows, err := db.Query(ctx, query, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var msgs []outbox.Outbox
	for rows.Next() {
		var msg outbox.Outbox
		err := rows.Scan(
			&msg.ID,
			&msg.AggregateType,
			&msg.AggregateID,
			&msg.EventType,
			&msg.PayloadJSON,
			&msg.CreatedAt,
			&msg.Status,
		)
		if err != nil {
			return nil, err
		}
		msgs = append(msgs, msg)
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	return msgs, nil
}

func (r *outboxRepository) MarkProcessed(ctx context.Context, id string) error {
	db := GetQueryer(ctx, r.pool)

	_, err := db.Exec(ctx, `
		UPDATE integration.outbox SET status = 'PROCESSED' WHERE id = $1::uuid
	`, id)
	return err
}
