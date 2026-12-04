package postgres

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/order-management-provisioning/internal/domain/outbox"
)

type outboxRepository struct {
	pool *pgxpool.Pool
}

func NewOutboxRepository(pool *pgxpool.Pool) outbox.OutboxRepository {
	return &outboxRepository{pool: pool}
}

type eventEnvelope struct {
	EventID       string          `json:"event_id"`
	EventType     string          `json:"event_type"`
	AggregateID   string          `json:"aggregate_id"`
	AggregateType string          `json:"aggregate_type"`
	OccurredAt    time.Time       `json:"occurred_at"`
	Payload       json.RawMessage `json:"payload"`
}

func mapEventName(eventType string) string {
	switch eventType {
	case "OrderCreated":
		return "ordering.order.created.v1"
	case "OrderValidating":
		return "ordering.order.validating.v1"
	case "OrderConfirmed":
		return "ordering.order.confirmed.v1"
	case "OrderProvisioningStarted":
		return "ordering.order.provisioning_started.v1"
	case "OrderActivated":
		return "ordering.order.activated.v1"
	case "OrderCompleted":
		return "ordering.order.completed.v1"
	case "OrderFailed":
		return "ordering.order.failed.v1"
	case "OrderCancelled":
		return "ordering.order.cancelled.v1"
	case "ProvisioningCreated":
		return "ordering.provisioning.created.v1"
	case "ProvisioningStarted":
		return "ordering.provisioning.started.v1"
	case "ProvisioningActivated":
		return "ordering.provisioning.activated.v1"
	case "ProvisioningSuspended":
		return "ordering.provisioning.suspended.v1"
	case "ProvisioningReactivated":
		return "ordering.provisioning.reactivated.v1"
	case "ProvisioningDeactivated":
		return "ordering.provisioning.deactivated.v1"
	case "ProvisioningFailed":
		return "ordering.provisioning.failed.v1"
	case "SIMAddedToInventory":
		return "ordering.sim.inventory.v1"
	case "SIMAssigned":
		return "ordering.sim.assigned.v1"
	case "SIMActivated":
		return "ordering.sim.activated.v1"
	case "SIMSuspended":
		return "ordering.sim.suspended.v1"
	case "SIMReactivated":
		return "ordering.sim.reactivated.v1"
	case "SIMTerminated":
		return "ordering.sim.terminated.v1"
	case "SIMReplaced":
		return "ordering.sim.replaced.v1"
	// Manual fulfilment queue (issue #68). These are already canonical
	// domain.entity.action.v1 names and are published unchanged.
	case "ordering.manual_task.created.v1",
		"ordering.manual_task.claimed.v1",
		"ordering.manual_task.released.v1",
		"ordering.manual_task.completed.v1",
		"ordering.manual_task.failed.v1",
		"ordering.manual_task.cancelled.v1":
		return eventType
	default:
		return fmt.Sprintf("ordering.unknown.%s.v1", eventType)
	}
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func (r *outboxRepository) Create(ctx context.Context, msg *outbox.Outbox) error {
	db := GetQueryer(ctx, r.pool)

	payload := json.RawMessage(msg.PayloadJSON)
	envelope := eventEnvelope{
		EventID:       newUUID(),
		EventType:     mapEventName(msg.EventType),
		AggregateID:   msg.AggregateID,
		AggregateType: msg.AggregateType,
		OccurredAt:    time.Now().UTC(),
		Payload:       payload,
	}
	envelopeJSON, err := json.Marshal(envelope)
	if err != nil {
		return fmt.Errorf("outbox marshal envelope: %w", err)
	}

	_, err = db.Exec(ctx, `
		INSERT INTO ordering.outbox (
			outbox_id, aggregate_id, aggregate_type,
			event_type, payload_json, status, created_at
		) VALUES (
			gen_random_uuid(), $1, $2,
			$3, $4, 'PENDING', NOW()
		)
	`,
		msg.AggregateID, msg.AggregateType,
		mapEventName(msg.EventType), string(envelopeJSON),
	)
	if err != nil {
		return fmt.Errorf("outbox insert: %w", err)
	}
	return nil
}

func (r *outboxRepository) GetPending(ctx context.Context, limit int) ([]outbox.Outbox, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT outbox_id, aggregate_id, aggregate_type,
		       event_type, payload_json, status, created_at
		FROM ordering.outbox
		WHERE status='PENDING'
		ORDER BY created_at ASC
		LIMIT $1
		FOR UPDATE SKIP LOCKED
	`, limit)
	if err != nil {
		return nil, fmt.Errorf("outbox get_pending: %w", err)
	}
	defer rows.Close()

	var msgs []outbox.Outbox
	for rows.Next() {
		var m outbox.Outbox
		if err := rows.Scan(
			&m.ID, &m.AggregateID, &m.AggregateType,
			&m.EventType, &m.PayloadJSON, &m.Status, &m.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("outbox scan: %w", err)
		}
		msgs = append(msgs, m)
	}
	return msgs, rows.Err()
}

func (r *outboxRepository) MarkProcessed(ctx context.Context, id string) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE ordering.outbox SET status='PROCESSED' WHERE outbox_id=$1::uuid
	`, id)
	if err != nil {
		return fmt.Errorf("outbox mark_processed: %w", err)
	}
	return nil
}
