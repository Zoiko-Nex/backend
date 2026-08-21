package postgres

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/fraud-risk/internal/domain/fraudcase"
)

type outboxRepository struct {
	pool *pgxpool.Pool
}

func NewOutboxRepository(pool *pgxpool.Pool) fraudcase.OutboxRepository {
	return &outboxRepository{pool: pool}
}

// EventEnvelope is the standard ZoikoNex event envelope (v2.3 spec §6.2).
type EventEnvelope struct {
	EventName     string          `json:"event_name"`
	EventID       string          `json:"event_id"`
	OccurredAt    string          `json:"occurred_at"`
	TenantID      string          `json:"tenant_id"`
	CorrelationID string          `json:"correlation_id"`
	Payload       json.RawMessage `json:"payload"`
}

// mapEventName converts domain event types to the standard naming convention:
// domain.entity.action.v1 (per platform spec §6.1)
func mapEventName(eventType string) string {
	switch eventType {
	// ── Fraud Case Events ─────────────────────────────────────────────────
	case "CaseOpened":
		return "fraud.case.opened.v1"
	case "CaseInvestigating":
		return "fraud.case.investigating.v1"
	case "CaseEscalated":
		return "fraud.case.escalated.v1"
	case "CaseResolved":
		return "fraud.case.resolved.v1"
	case "CaseMarkedFalsePositive":
		return "fraud.case.false_positive.v1"
	case "CaseClosed":
		return "fraud.case.closed.v1"
	case "CaseRiskScoreUpdated":
		return "fraud.case.risk_score_updated.v1"

	// ── Fraud Rule Events ─────────────────────────────────────────────────
	case "RuleCreated":
		return "fraud.rule.created.v1"
	case "RuleActivated":
		return "fraud.rule.activated.v1"
	case "RuleDisabled":
		return "fraud.rule.disabled.v1"
	case "RuleArchived":
		return "fraud.rule.archived.v1"

	// ── Risk Signal Events ────────────────────────────────────────────────
	case "SignalIngested":
		return "fraud.signal.ingested.v1"

	default:
		return "fraud.unknown.event.v1"
	}
}

func newOutboxUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40 // Version 4
	b[8] = (b[8] & 0x3f) | 0x80 // Variant is 10
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func (r *outboxRepository) Create(ctx context.Context, msg *fraudcase.Outbox) error {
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
	if tenantID == "" && msg.AggregateType == "FraudCase" {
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
		return fmt.Errorf("failed to marshal event envelope: %w", err)
	}

	msg.PayloadJSON = string(envelopeJSON)
	msg.EventType = mappedName

	query := `
		INSERT INTO fraud.outbox (id, aggregate_type, aggregate_id, event_type, payload_json, created_at, status)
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
		return fmt.Errorf("failed to create outbox record: %w", err)
	}

	msg.ID = idStr
	msg.CreatedAt = returnCreatedAt
	msg.Status = status
	return nil
}

func (r *outboxRepository) GetPending(ctx context.Context, limit int) ([]fraudcase.Outbox, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT id, aggregate_type, aggregate_id, event_type, payload_json, created_at, status
		FROM fraud.outbox
		WHERE status = 'PENDING'
		ORDER BY created_at ASC
		LIMIT $1
	`

	rows, err := db.Query(ctx, query, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to get pending outbox records: %w", err)
	}
	defer rows.Close()

	var msgs []fraudcase.Outbox
	for rows.Next() {
		var msg fraudcase.Outbox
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
			return nil, fmt.Errorf("failed to scan outbox row: %w", err)
		}
		msg.ID = idUUID
		msg.AggregateID = aggregateIDUUID
		msgs = append(msgs, msg)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error during outbox row iteration: %w", err)
	}

	return msgs, nil
}

// MarkFailed records the reason a publish failed and parks the message once it
// has used up its retries.
//
// The poller previously had no failure path at all — on a publish error it
// logged and moved on, leaving the row PENDING, so a message that could never
// publish was retried on every poll indefinitely. fraud.outbox has carried
// retry_count and last_error since 000001; only the code to use them was
// missing.
//
// Bounded the same way reporting-regulatory does it: increment on every
// attempt, and flip to FAILED only when the count reaches maxRetries, so a
// transient broker outage recovers on its own and a poison message stops.
func (r *outboxRepository) MarkFailed(ctx context.Context, id, lastError string, maxRetries int) error {
	db := GetQueryer(ctx, r.pool)

	query := `
		UPDATE fraud.outbox
		SET retry_count = retry_count + 1,
		    last_error  = $2,
		    status      = CASE WHEN retry_count + 1 >= $3 THEN 'FAILED' ELSE status END
		WHERE id = $1::uuid
	`

	_, err := db.Exec(ctx, query, id, lastError, maxRetries)
	return err
}

func (r *outboxRepository) MarkProcessed(ctx context.Context, id string) error {
	db := GetQueryer(ctx, r.pool)

	query := `
		UPDATE fraud.outbox
		SET status = 'PROCESSED', processed_at = NOW()
		WHERE id = $1::uuid
	`

	_, err := db.Exec(ctx, query, id)
	return err
}
