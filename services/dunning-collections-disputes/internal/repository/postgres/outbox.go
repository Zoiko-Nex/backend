package postgres

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zoiko/zoikonex/packages/platform/contextkeys"
	"zoikonex/dunning-collections-disputes/internal/domain/outbox"
)

type outboxRepository struct{ pool *pgxpool.Pool }

func NewOutboxRepository(pool *pgxpool.Pool) outbox.Repository {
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
	switch eventType {
	case "CaseOpened":
		return "dunning.case.opened.v1"
	case "NoticeIssued":
		return "dunning.case.notice_issued.v1"
	case "CaseEscalated":
		return "dunning.case.escalated.v1"
	case "HandedToCollections":
		return "dunning.case.collections.v1"
	case "CaseResolved":
		return "dunning.case.resolved.v1"
	case "CaseWrittenOff":
		return "dunning.case.written_off.v1"
	case "DisputeOpened":
		return "dunning.dispute.opened.v1"
	case "DisputeInvestigating":
		return "dunning.dispute.investigating.v1"
	case "DisputeResolvedInFavour":
		return "dunning.dispute.resolved_in_favour.v1"
	case "DisputeResolvedAgainst":
		return "dunning.dispute.resolved_against.v1"
	case "DisputePartiallyAdjusted":
		return "dunning.dispute.partially_adjusted.v1"
	case "DisputeClosed":
		return "dunning.dispute.closed.v1"
	case "GracePeriodStarted":
		return "dunning.case.grace_period_started.v1"
	case "WarningIssued":
		return "dunning.case.warning_issued.v1"
	case "FinalNoticeSent":
		return "dunning.case.final_notice_sent.v1"
	case "ServiceRestricted":
		return "dunning.case.service_restricted.v1"
	case "ServiceSuspended":
		return "dunning.case.service_suspended.v1"
	case "PaymentRetryAttempted":
		return "dunning.case.payment_retry_attempted.v1"
	case "DisputeWrittenOff":
		return "dunning.dispute.written_off.v1"
	default:
		if isFullName(eventType) {
			return eventType
		}
		return "dunning.unknown.v1"
	}
}

// isFullName: newer code names its events in full, and their payload is the
// event itself rather than the whole outbox message.
func isFullName(eventType string) bool { return strings.HasPrefix(eventType, "dunning.") }

func newEventID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func (r *outboxRepository) Create(ctx context.Context, msg *outbox.Message) error {
	db := GetQueryer(ctx, r.pool)

	inner := []byte(msg.PayloadJSON)
	if !isFullName(msg.EventType) {
		inner, _ = json.Marshal(msg)
	}
	correlationID, _ := contextkeys.CorrelationID(ctx)
	envelope := eventEnvelope{
		EventName:  mapEventName(msg.EventType),
		EventID:    newEventID(),
		OccurredAt: time.Now().UTC().Format(time.RFC3339Nano),
		TenantID:   msg.TenantID,

		CorrelationID: correlationID,
		Payload:       json.RawMessage(inner),
	}
	payload, err := json.Marshal(envelope)
	if err != nil {
		return fmt.Errorf("outbox marshal: %w", err)
	}

	_, err = db.Exec(ctx, `
		INSERT INTO dunning.outbox
		  (aggregate_type, aggregate_id, event_type, payload_json, status,
		   schema_version, tenant_id, brand_id)
		VALUES ($1, $2::uuid, $3, $4::jsonb, 'PENDING', 'v1',
		        NULLIF($5,'')::uuid, NULLIF($6,'')::uuid)`,
		msg.AggregateType,
		msg.AggregateID,
		mapEventName(msg.EventType),
		string(payload),
		msg.TenantID,
		msg.BrandID,
	)
	return err
}

// GetPending returns the oldest PENDING outbox messages for the relay to
// publish. Only the oldest unsent one of each record is given, so a send that
// fails is never overtaken by a later event about the same record: billing must
// not see "restored" before "suspended".
func (r *outboxRepository) GetPending(ctx context.Context, limit int) ([]outbox.Message, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, aggregate_type, aggregate_id, event_type, payload_json,
		       status, schema_version, COALESCE(tenant_id::text,''), COALESCE(brand_id::text,'')
		FROM dunning.outbox o
		WHERE status = 'PENDING' AND NOT EXISTS (SELECT 1 FROM dunning.outbox e
			WHERE e.status = 'PENDING' AND e.aggregate_id = o.aggregate_id AND (e.created_at, e.id) < (o.created_at, o.id))
		ORDER BY created_at ASC
		LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("outbox get pending: %w", err)
	}
	defer rows.Close()

	var msgs []outbox.Message
	for rows.Next() {
		var m outbox.Message
		if err := rows.Scan(&m.ID, &m.AggregateType, &m.AggregateID, &m.EventType,
			&m.PayloadJSON, &m.Status, &m.SchemaVersion, &m.TenantID, &m.BrandID); err != nil {
			return nil, fmt.Errorf("outbox scan: %w", err)
		}
		msgs = append(msgs, m)
	}
	return msgs, rows.Err()
}

// MarkProcessed flips a message to PROCESSED. The status guard makes the relay
// idempotent under at-least-once polling: a row already processed is a no-op.
func (r *outboxRepository) MarkProcessed(ctx context.Context, id string) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE dunning.outbox
		SET status = 'PROCESSED', processed_at = NOW()
		WHERE id = $1::uuid AND status = 'PENDING'`, id)
	return err
}

// MarkFailed records a publish error and bumps retry_count. The message stays
// PENDING and is sent again: an event is never given up because Kafka was away.
func (r *outboxRepository) MarkFailed(ctx context.Context, id, reason string) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE dunning.outbox
		SET retry_count = retry_count + 1, last_error = $2
		WHERE id = $1::uuid`, id, reason)
	return err
}
