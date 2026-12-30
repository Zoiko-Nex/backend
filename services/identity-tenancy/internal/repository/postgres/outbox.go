package postgres

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/identity-tenancy/internal/domain/audit"
)

type outboxRepository struct {
	pool *pgxpool.Pool
}

func NewOutboxRepository(pool *pgxpool.Pool) audit.OutboxRepository {
	return &outboxRepository{pool: pool}
}

type EventEnvelope struct {
	EventName     string          `json:"event_name"`
	EventID       string          `json:"event_id"`
	OccurredAt    string          `json:"occurred_at"`
	TenantID      string          `json:"tenant_id"`
	CorrelationID string          `json:"correlation_id"`
	Payload       json.RawMessage `json:"payload"`
}

var eventNamePattern = regexp.MustCompile(`^[a-z_]+(\.[a-z_]+){2}\.v[0-9]+$`)

func mapEventName(eventType string) string {
	switch eventType {
	case "TenantProvisioned":
		return "tenancy.tenant.provisioned.v1"
	case "TenantActivated":
		return "tenancy.tenant.activated.v1"
	case "TenantSuspended":
		return "tenancy.tenant.suspended.v1"
	case "TenantReactivated":
		return "tenancy.tenant.reactivated.v1"
	case "TenantArchived":
		return "tenancy.tenant.archived.v1"
	case "UserRegistered":
		return "identity.user.registered.v1"
	case "UserSuspended":
		return "identity.user.suspended.v1"
	case "UserReactivated":
		return "identity.user.reactivated.v1"
	case "UserArchived":
		return "identity.user.archived.v1"
	case "UserEmailUpdated":
		return "identity.user.email_updated.v1"
	case "SessionStarted":
		return "identity.session.started.v1"
	case "SessionRevoked":
		return "identity.session.revoked.v1"
	case "AllUserSessionsRevoked":
		return "identity.session.all_revoked.v1"
	case "APIKeyIssued":
		return "identity.service_account.api_key_issued.v1"
	case "APIKeyRevoked":
		return "identity.service_account.api_key_revoked.v1"
	case "OAuthClientRegistered":
		return "identity.service_account.oauth_client_registered.v1"
	case "OAuthClientSecretRotated":
		return "identity.service_account.oauth_client_secret_rotated.v1"
	case "CredentialPasswordUpdated":
		return "identity.credential.password_updated.v1"
	case "WebAuthnCredentialAdded":
		return "identity.credential.webauthn_added.v1"
	case "RoleCreated":
		return "authorization.role.created.v1"
	case "PermissionCreated":
		return "authorization.permission.created.v1"
	case "GroupMemberAdded":
		return "authorization.group.member_added.v1"
	case "SubjectErased":
		return "identity.subject.erased.v1"
	case "GroupMemberRemoved":
		return "authorization.group.member_removed.v1"
	case "BrandAdded":
		return "tenancy.brand.added.v1"
	case "CredentialInitialized":
		return "identity.credential.initialized.v1"
	case "CredentialLocked":
		return "identity.credential.locked.v1"
	case "GroupCreated":
		return "authorization.group.created.v1"
	case "PolicyPublished":
		return "authorization.policy.published.v1"
	case "RoleMemberAdded":
		return "authorization.role.member_added.v1"
	case "RoleMemberRemoved":
		return "authorization.role.member_removed.v1"
	case "ServiceAccountCreated":
		return "identity.service_account.created.v1"
	case "ServiceAccountReactivated":
		return "identity.service_account.reactivated.v1"
	case "ServiceAccountSuspended":
		return "identity.service_account.suspended.v1"
	case "ServiceAccountTerminated":
		return "identity.service_account.terminated.v1"
	case "UserActivated":
		return "identity.user.activated.v1"
	case "UserTerminated":
		return "identity.user.terminated.v1"
	case "UserUnlocked":
		return "identity.user.unlocked.v1"
	case "MFADisabled":
		return "identity.mfa.disabled.v1"
	case "MFAEnrolled":
		return "identity.mfa.enrolled.v1"
	case "MFARecoveryCodesRegenerated":
		return "identity.mfa.recovery_codes_regenerated.v1"
	case "StepUpConfirmed":
		return "identity.mfa.step_up_confirmed.v1"
	case "TenantMFAPolicyChanged":
		return "tenancy.tenant.mfa_policy_changed.v1"
	default:
		if eventNamePattern.MatchString(eventType) { // already the published name
			return eventType
		}
		return "identity.unknown.event.v1"
	}
}

func newOutboxUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40 // Version 4
	b[8] = (b[8] & 0x3f) | 0x80 // Variant is 10
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func (r *outboxRepository) Create(ctx context.Context, msg *audit.Outbox) error {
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
	if tenantID == "" && msg.AggregateType == "Tenant" {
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
		INSERT INTO audit.outbox (id, aggregate_type, aggregate_id, event_type, payload_json, created_at, status)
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

func (r *outboxRepository) GetPending(ctx context.Context, limit int) ([]audit.Outbox, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT id, aggregate_type, aggregate_id, event_type, payload_json, created_at, status
		FROM audit.outbox
		WHERE status = 'PENDING'
		ORDER BY created_at ASC
		LIMIT $1
	`

	rows, err := db.Query(ctx, query, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var msgs []audit.Outbox
	for rows.Next() {
		var msg audit.Outbox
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
			return nil, err
		}
		msg.ID = idUUID
		msg.AggregateID = aggregateIDUUID
		msgs = append(msgs, msg)
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	return msgs, nil
}

func (r *outboxRepository) MarkProcessed(ctx context.Context, id string) error {
	db := GetQueryer(ctx, r.pool)

	query := `
		UPDATE audit.outbox
		SET status = 'PROCESSED'
		WHERE id = $1::uuid
	`

	_, err := db.Exec(ctx, query, id)
	return err
}
