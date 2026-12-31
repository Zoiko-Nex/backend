package postgres

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/customer-account/internal/domain/outbox"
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
		"PartyCreated":            "customer.party.created.v1",
		"PartyUpdated":            "customer.party.updated.v1",
		"CustomerCreated":         "customer.customer.created.v1",
		"CustomerUpdated":         "customer.customer.updated.v1",
		"CustomerActivated":       "customer.customer.activated.v1",
		"CustomerSuspended":       "customer.customer.suspended.v1",
		"CustomerTerminated":      "customer.customer.terminated.v1",
		"AccountCreated":          "customer.account.created.v1",
		"AccountUpdated":          "customer.account.updated.v1",
		"AccountClosed":           "customer.account.closed.v1",
		"AddressAdded":            "customer.address.added.v1",
		"AddressUpdated":          "customer.address.updated.v1",
		"ContactAdded":            "customer.contact.added.v1",
		"ContactReplaced":         "customer.contact.replaced.v1",
		"ContactVerified":         "customer.contact.verified.v1",
		"CustomerDetailsErased":   "customer.customer.details_erased.v1",
		"CustomerConsentRecorded": "customer.consent.recorded.v1",
		"CustomerLanguageChosen":  "customer.customer.language_chosen.v1",

		"PrivacyRequestOpened":   "customer.privacy_request.opened.v1",
		"PrivacyRequestVerified": "customer.privacy_request.verified.v1",
		"PrivacyCopyMade":        "customer.privacy_request.copy_made.v1",
		"PrivacyErasureApproved": "customer.privacy_request.erasure_approved.v1",
		"PrivacyRequestClosed":   "customer.privacy_request.closed.v1",
		"LegalHoldPlaced":        "customer.legal_hold.placed.v1",
		"LegalHoldLifted":        "customer.legal_hold.lifted.v1",
		"PrivacySettingsSaved":   "customer.privacy_settings.saved.v1",

		"PreferenceUpdated": "customer.preference.updated.v1",

		"MessageSettingsSaved":     "customer.message_settings.saved.v1",
		"MessageSenderConfirmed":   "customer.message_settings.confirmed.v1",
		"MessageTemplateDrafted":   "customer.message_template.drafted.v1",
		"MessageTemplateApproved":  "customer.message_template.approved.v1",
		"MessageTemplateRejected":  "customer.message_template.rejected.v1",
		"MessageTemplateWithdrawn": "customer.message_template.withdrawn.v1",
		"MessageAccepted":          "customer.message.accepted.v1",
		"MessageFailed":            "customer.message.failed.v1",
		"MessageOutcomeUnknown":    "customer.message.outcome_unknown.v1",
		"MessageResent":            "customer.message.resent.v1",

		"TicketSettingsSaved": "customer.ticket_settings.saved.v1",
		"TicketOpened":        "customer.ticket.opened.v1",
		"TicketChanged":       "customer.ticket.changed.v1",
		"TicketEntryAdded":    "customer.ticket.entry_added.v1",
		"TicketWordsRemoved":  "customer.ticket.words_removed.v1",
		"TicketEscalated":     "customer.ticket.escalated.v1",
		"TicketSolved":        "customer.ticket.solved.v1",
		"TicketReopened":      "customer.ticket.reopened.v1",
		"TicketClosed":        "customer.ticket.closed.v1",
	}
	if name, ok := m[eventType]; ok {
		return name
	}
	// Customers, parties and accounts already give the full name.
	if strings.HasPrefix(eventType, "customer.") {
		return eventType
	}
	return "customer.unknown.event.v1"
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
		INSERT INTO customer.outbox (id, aggregate_type, aggregate_id, event_type, payload_json, status, created_at)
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
		FROM customer.outbox WHERE status = 'PENDING'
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
	_, err := db.Exec(ctx, `UPDATE customer.outbox SET status='PROCESSED' WHERE id=$1::uuid`, id)
	return err
}
