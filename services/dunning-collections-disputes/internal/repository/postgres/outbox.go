package postgres

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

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
	default:
		return "dunning.unknown.v1"
	}
}

func newEventID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func (r *outboxRepository) Create(ctx context.Context, msg *outbox.Message) error {
	db := GetQueryer(ctx, r.pool)

	inner, _ := json.Marshal(msg)
	envelope := eventEnvelope{
		EventName:  mapEventName(msg.EventType),
		EventID:    newEventID(),
		OccurredAt: time.Now().UTC().Format(time.RFC3339Nano),
		TenantID:   msg.TenantID,
		Payload:    json.RawMessage(inner),
	}
	payload, err := json.Marshal(envelope)
	if err != nil {
		return fmt.Errorf("outbox marshal: %w", err)
	}

	_, err = db.Exec(ctx, `
		INSERT INTO dunning.outbox
		  (aggregate_type, aggregate_id, event_type, payload_json, status,
		   schema_version, tenant_id, brand_id)
		VALUES ($1, $2::uuid, $3, $4::jsonb, 'PENDING', 'v1', $5::uuid, $6::uuid)`,
		msg.AggregateType,
		msg.AggregateID,
		mapEventName(msg.EventType),
		string(payload),
		msg.TenantID,
		msg.BrandID,
	)
	return err
}
