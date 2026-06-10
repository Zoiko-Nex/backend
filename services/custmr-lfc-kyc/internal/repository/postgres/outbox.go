package postgres

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/custmr-lfc-kyc/internal/domain/outbox"
)

type outboxRepository struct {
	pool *pgxpool.Pool
}

func NewOutboxRepository(pool *pgxpool.Pool) outbox.OutboxRepository {
	return &outboxRepository{pool: pool}
}

type eventEnvelope struct {
	EventName     string          `json:"event_name"`
	EventID       string          `json:"event_id"`
	OccurredAt    string          `json:"occurred_at"`
	TenantID      string          `json:"tenant_id"`
	CorrelationID string          `json:"correlation_id"`
	Payload       json.RawMessage `json:"payload"`
}

func mapEventName(eventType string) string {
	m := map[string]string{
		"KYCCaseOpened":     "kyc.case.opened.v1",
		"KYCCaseSubmitted":  "kyc.case.submitted.v1",
		"KYCReviewStarted":  "kyc.case.review_started.v1",
		"KYCApproved":       "kyc.case.approved.v1",
		"KYCRejected":       "kyc.case.rejected.v1",
		"KYCExpired":        "kyc.case.expired.v1",
		"DocumentUploaded":  "kyc.document.uploaded.v1",
		"DocumentVerified":  "kyc.document.verified.v1",
		"DocumentRejected":  "kyc.document.rejected.v1",
		"LifecycleRecorded": "kyc.lifecycle.recorded.v1",
	}
	if name, ok := m[eventType]; ok {
		return name
	}
	return "kyc.unknown.event.v1"
}

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func (r *outboxRepository) Create(ctx context.Context, msg *outbox.Outbox) error {
	db := GetQueryer(ctx, r.pool)

	now := time.Now().UTC()
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = now
	}
	if msg.ID == "" {
		msg.ID = newUUID()
	}

	tenantID := GetTenantID(ctx)
	if tenantID == "" {
		tenantID = "00000000-0000-0000-0000-000000000000"
	}
	correlationID := GetCorrelationID(ctx)
	if correlationID == "" {
		correlationID = "00000000-0000-0000-0000-000000000000"
	}

	mappedName := mapEventName(msg.EventType)
	envelope := eventEnvelope{
		EventName:     mappedName,
		EventID:       msg.ID,
		OccurredAt:    msg.CreatedAt.Format(time.RFC3339),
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

	var retID string
	var retAt time.Time
	var retStatus string
	err = db.QueryRow(ctx, `
		INSERT INTO kyc.outbox (id, aggregate_type, aggregate_id, event_type, payload_json, status, created_at)
		VALUES ($1::uuid, $2, $3::uuid, $4, $5::jsonb, COALESCE(NULLIF($6,''),'PENDING'), $7)
		RETURNING id, created_at, status
	`,
		msg.ID, msg.AggregateType, msg.AggregateID, msg.EventType, msg.PayloadJSON, msg.Status, msg.CreatedAt,
	).Scan(&retID, &retAt, &retStatus)
	if err != nil {
		return fmt.Errorf("outbox create: %w", err)
	}
	msg.ID = retID
	msg.CreatedAt = retAt
	msg.Status = retStatus
	return nil
}

func (r *outboxRepository) GetPending(ctx context.Context, limit int) ([]outbox.Outbox, error) {
	db := GetQueryer(ctx, r.pool)
	rows, err := db.Query(ctx, `
		SELECT id, aggregate_type, aggregate_id, event_type, payload_json, created_at, status
		FROM kyc.outbox WHERE status = 'PENDING'
		ORDER BY created_at ASC LIMIT $1
		FOR UPDATE SKIP LOCKED
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var msgs []outbox.Outbox
	for rows.Next() {
		var m outbox.Outbox
		if err := rows.Scan(&m.ID, &m.AggregateType, &m.AggregateID, &m.EventType, &m.PayloadJSON, &m.CreatedAt, &m.Status); err != nil {
			return nil, err
		}
		msgs = append(msgs, m)
	}
	return msgs, rows.Err()
}

func (r *outboxRepository) MarkProcessed(ctx context.Context, id string) error {
	db := GetQueryer(ctx, r.pool)
	_, err := db.Exec(ctx, `UPDATE kyc.outbox SET status='PROCESSED' WHERE id=$1::uuid`, id)
	return err
}
