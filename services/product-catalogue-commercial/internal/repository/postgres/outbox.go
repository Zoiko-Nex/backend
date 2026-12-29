package postgres

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/product-catalogue-commercial/internal/domain/outbox"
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
		"ProductCreated":              "catalogue.product.created.v1",
		"ProductSubmittedForReview":   "catalogue.product.submitted_for_review.v1",
		"ProductActivated":            "catalogue.product.activated.v1",
		"ProductSuspended":            "catalogue.product.suspended.v1",
		"ProductRetired":              "catalogue.product.retired.v1",
		// Carrier mapping and sellability (issue #226).
		"ProductCarrierMappingRecorded":     "catalogue.product.carrier_mapping_recorded.v1",
		"ProductCarrierProofRecorded":       "catalogue.product.carrier_proof_recorded.v1",
		"ProductCarrierMappingVerified":     "catalogue.product.carrier_mapping_verified.v1",
		"ProductEndToEndTestRecorded":       "catalogue.product.end_to_end_test_recorded.v1",
		"ProductCommercialApprovalRecorded": "catalogue.product.commercial_approval_recorded.v1",
		"ProductAllowancesRecorded":         "catalogue.product.allowances_recorded.v1",
		"OfferCreated":                "catalogue.offer.created.v1",
		"OfferActivated":              "catalogue.offer.activated.v1",
		"OfferExpired":                "catalogue.offer.expired.v1",
		"OfferRetired":                "catalogue.offer.retired.v1",
		"PriceRuleCreated":            "catalogue.price_rule.created.v1",
		"PriceRuleUpdated":            "catalogue.price_rule.updated.v1",
	}
	if name, ok := m[eventType]; ok {
		return name
	}
	return "catalogue.unknown.event.v1"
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

	query := `
		INSERT INTO catalogue.outbox (id, aggregate_type, aggregate_id, event_type, payload_json, status, created_at)
		VALUES ($1::uuid, $2, $3::uuid, $4, $5::jsonb, COALESCE(NULLIF($6,''),'PENDING'), $7)
		RETURNING id, created_at, status
	`
	var retID string
	var retAt time.Time
	var retStatus string
	err = db.QueryRow(ctx, query,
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
	query := `
		SELECT id, aggregate_type, aggregate_id, event_type, payload_json, created_at, status
		FROM catalogue.outbox WHERE status = 'PENDING'
		ORDER BY created_at ASC LIMIT $1
	`
	rows, err := db.Query(ctx, query, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var msgs []outbox.Outbox
	for rows.Next() {
		var m outbox.Outbox
		var id, aggID string
		if err := rows.Scan(&id, &m.AggregateType, &aggID, &m.EventType, &m.PayloadJSON, &m.CreatedAt, &m.Status); err != nil {
			return nil, err
		}
		m.ID = id
		m.AggregateID = aggID
		msgs = append(msgs, m)
	}
	return msgs, rows.Err()
}

func (r *outboxRepository) MarkProcessed(ctx context.Context, id string) error {
	db := GetQueryer(ctx, r.pool)
	_, err := db.Exec(ctx, `UPDATE catalogue.outbox SET status='PROCESSED' WHERE id=$1::uuid`, id)
	return err
}
