package postgres

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zoiko/zoikonex/packages/platform/eventenvelope"

	"zoikonex/integration-ecosystem/internal/domain/outbox"
)

type outboxRepository struct {
	pool *pgxpool.Pool
}

func NewOutboxRepository(pool *pgxpool.Pool) outbox.OutboxRepository {
	return &outboxRepository{pool: pool}
}

// producerService names this service on every event it emits. It is a required
// envelope field (INT-EVT-002) and was absent entirely.
const producerService = "integration-ecosystem"

// eventNames maps a domain event type onto its canonical event name.
//
// It was a switch whose default returned "integration.unknown.event.v1", so any
// event type not listed was published under a name no consumer subscribes to and
// nothing said so. Every event added since — connector certification and
// decommissioning, inbound webhook receipt — landed there silently.
//
// A map rather than a switch so the unmapped case can be detected instead of
// defaulted, and so adding an event means adding a line here rather than
// remembering that a default exists.
var eventNames = map[string]string{
	"ConnectorRegistered":      "integration.connector.registered.v1",
	"ConnectorContracted":      "integration.connector.contracted.v1",
	"ConnectorSandboxOpened":   "integration.connector.sandbox_opened.v1",
	"ConnectorCertified":       "integration.connector.certified.v1",
	"ConnectorActivated":       "integration.connector.activated.v1",
	"ConnectorSuspended":       "integration.connector.suspended.v1",
	"ConnectorResumed":         "integration.connector.resumed.v1",
	"ConnectorTimeoutChanged":  "integration.connector.timeout_changed.v1",
	"ConnectorDecommissioning": "integration.connector.decommissioning.v1",
	"ConnectorArchived":        "integration.connector.archived.v1",
	"ConnectorRetired":         "integration.connector.retired.v1",
	"DLQRecordEnqueued":        "integration.dlq.record.enqueued.v1",
	"DLQRecordReprocessed":     "integration.dlq.record.reprocessed.v1",
	"DLQRecordWrittenOff":      "integration.dlq.record.written_off.v1",

	// Everything below this line was reaching the default and being published as
	// integration.unknown.event.v1. Onboarding, certification, credential
	// lifecycle, the capability matrix, webhook subscriptions and both failure
	// events — none of them were addressable by a consumer, and nothing said so.
	"ConnectorActivationRequested":            "integration.connector.activation_requested.v1",
	"ConnectorQualificationRecorded":          "integration.connector.qualification_recorded.v1",
	"ConnectorActivationApprovalRecorded":     "integration.connector.activation_approval_recorded.v1",
	"ConnectorCredentialSubmitted":            "integration.connector.credential_submitted.v1",
	"ConnectorCredentialRevoked":              "integration.connector.credential_revoked.v1",
	"ConnectorCredentialCompromised":          "integration.connector.credential_compromised.v1",
	"ConnectorOperationRegistered":            "integration.connector.operation_registered.v1",
	"ConnectorOperationCertified":             "integration.connector.operation_certified.v1",
	"ConnectorOperationRevoked":               "integration.connector.operation_revoked.v1",
	"ConnectorInvocationFailed":               "integration.connector.invocation_failed.v1",
	"ConnectorResultCodesImported":            "integration.connector.result_codes_imported.v1",
	"ConnectorCommercialDetailsDeclared":      "integration.connector.commercial_details_declared.v1",
	"ConnectorOperationCompletionDeadlineSet": "integration.connector.operation_completion_deadline_set.v1",
	"ConnectorUATOpened":                      "integration.connector.uat_opened.v1",
	"ConnectorCallbackEndpointCreated":        "integration.connector.callback_endpoint_created.v1",
	"ConnectorCallbackEndpointUpdated":        "integration.connector.callback_endpoint_updated.v1",
	"ProviderCallbackMatched":                 "integration.provider_callback.matched.v1",
	"ConnectorActivationWithdrawn":            "integration.connector.activation_withdrawn.v1",
	"ConnectorTestSubscriberAdded":            "integration.connector.test_subscriber_added.v1",
	"ConnectorTestSubscriberRemoved":          "integration.connector.test_subscriber_removed.v1",
	"ConnectorRatePolicySet":                  "integration.connector.rate_policy_set.v1",
	"ConnectorRatePolicyRemoved":              "integration.connector.rate_policy_removed.v1",
	"ConnectorBrandAuthorizationAdded":        "integration.connector.brand_authorization_added.v1",
	"ConnectorBrandAuthorizationRevoked":      "integration.connector.brand_authorization_revoked.v1",
	"WebhookSubscriptionRegistered":           "integration.webhook.subscription_registered.v1",
	"WebhookSubscriptionSecretRotated":        "integration.webhook.subscription_secret_rotated.v1",
	"WebhookSubscriptionPaused":               "integration.webhook.subscription_paused.v1",
	"WebhookSubscriptionResumed":              "integration.webhook.subscription_resumed.v1",
	"WebhookDeliveryFailed":                   "integration.webhook.delivery_failed.v1",
	// Incidents (RUNBOOK §8.6): what on-call routing subscribes to.
	"IncidentOpened":        "integration.incident.opened.v1",
	"IncidentStatusChanged": "integration.incident.status_changed.v1",
}

// canonicalEventName matches the platform naming convention,
// domain.entity.action.vN. A name already in that shape passes through: the DLQ
// accepts a failed event from any domain, so "payment.capture.failed.v1" is a
// legitimate event type to carry here and is not this service's to rename.
var canonicalEventName = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+\.v[0-9]+$`)

// mapEventName resolves a canonical event name, reporting whether it knew one.
//
// A caller that emits an unmapped type gets an error rather than a message
// published under a name nobody reads. The outbox write is inside the same
// transaction as the state change, so failing here rolls back the state change
// too — which is the correct outcome: a domain change whose event cannot be
// addressed has not really happened as far as the rest of the platform is
// concerned (INT-EVT-004).
func mapEventName(eventType string) (string, bool) {
	// An event type already in domain.entity.action.vN form passes through.
	// Newer call sites construct the name directly rather than going through a
	// domain event type — the inbound webhook gateway does — and the DLQ carries
	// failed events belonging to other domains.
	if canonicalEventName.MatchString(eventType) {
		return eventType, true
	}
	name, ok := eventNames[eventType]
	return name, ok
}

// eventVersionFrom reads the trailing .vN of a canonical name. The envelope
// carries it separately from the name, and deriving it here keeps the two from
// disagreeing.
func eventVersionFrom(eventName string) string {
	if idx := strings.LastIndex(eventName, ".v"); idx >= 0 {
		return eventName[idx+1:]
	}
	return "v1"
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

	mappedName, known := mapEventName(msg.EventType)
	if !known {
		return fmt.Errorf("outbox: no canonical event name for %q — publishing it would "+
			"emit integration.unknown.event.v1, which no consumer subscribes to; "+
			"add it to eventNames", msg.EventType)
	}

	// INT-EVT-001/002: the locked canonical envelope, not a local reduction of
	// it. The previous struct carried six of the fifteen fields — no
	// event_version, schema_version, producer_service, brand_id, causation_id,
	// trace_id, idempotency_key, evidence_id or jurisdiction_code — so a consumer
	// could not tell which schema it was reading or which service emitted it.
	envelope := eventenvelope.Envelope{
		EventID:         eventID,
		EventName:       mappedName,
		EventVersion:    eventVersionFrom(mappedName),
		SchemaVersion:   eventVersionFrom(mappedName),
		OccurredAt:      createdAt,
		ProducerService: producerService,
		TenantID:        tenantID,
		BrandID:         GetBrandID(ctx),
		CorrelationID:   correlationID,
		CausationID:     msg.CausationID,
		Payload:         json.RawMessage(msg.PayloadJSON),
	}
	// published_at belongs to the relay, which is what actually publishes.
	if err := envelope.Validate(); err != nil {
		return fmt.Errorf("outbox: %s would be published with an invalid envelope: %w", mappedName, err)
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
