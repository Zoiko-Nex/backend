package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/customer-account/internal/domain/emailcode"
	"zoikonex/customer-account/internal/domain/message"
)

type messageRepository struct{ pool *pgxpool.Pool }

func NewMessageRepository(pool *pgxpool.Pool) message.Repository {
	return &messageRepository{pool: pool}
}

func (r *messageRepository) q(ctx context.Context) Queryer { return GetQueryer(ctx, r.pool) }

// one runs a query for one row; no row is nil.
func one[T any](row pgx.Row, scan func(pgx.Row) (*T, error)) (*T, error) {
	v, err := scan(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return v, err
}

func found[T any](v *T, err error) (*T, error) {
	if err == nil && v == nil {
		return nil, message.ErrNotFound
	}
	return v, err
}

func many[T any](rows pgx.Rows, err error, scan func(pgx.Row) (*T, error)) ([]T, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *v)
	}
	return out, rows.Err()
}

func forUpdate(lock bool) string {
	if lock {
		return " FOR UPDATE"
	}
	return ""
}

// changed turns an update that found nothing into ErrConflict.
func (r *messageRepository) changed(ctx context.Context, what, query string, args ...any) error {
	tag, err := r.q(ctx).Exec(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: it was changed meanwhile, read it again", message.ErrConflict)
	}
	return nil
}

// ─── Sender ──────────────────────────────────────────────────────────────────

func scanMessageSettings(row pgx.Row) (*message.Settings, error) {
	var s message.Settings
	return &s, row.Scan(&s.TenantID, &s.BrandID, &s.SenderName, &s.ReplyAddress, &s.SendFromReply, &s.Locale, &s.SecondPerson,
		&s.VerifiedAt, &s.VerifiedBy, &s.CodeHash, &s.CodeSentAt, &s.CodeAttempts, &s.UpdatedBy, &s.Reason, &s.EvidenceID, &s.Version)
}

func (r *messageRepository) Settings(ctx context.Context, tenantID, brandID string, lock bool) (*message.Settings, error) {
	return one(r.q(ctx).QueryRow(ctx, `SELECT tenant_id::text, brand_id::text, sender_name, reply_address, send_from_reply_address, locale,
			second_person_required, verified_at, verified_by, code_hash, code_sent_at, code_attempts, updated_by, reason, evidence_id, version
		FROM customer.message_settings WHERE tenant_id = $1::uuid AND brand_id = $2::uuid`+forUpdate(lock), tenantID, brandID), scanMessageSettings)
}

// SaveSettings writes the settings if nobody changed them since s.Version was
// read. A new address drops the old proof and any code on its way.
func (r *messageRepository) SaveSettings(ctx context.Context, s *message.Settings) error {
	err := r.q(ctx).QueryRow(ctx, `INSERT INTO customer.message_settings AS m (tenant_id, brand_id, sender_name, reply_address,
			send_from_reply_address, locale, second_person_required, updated_by, reason, evidence_id)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (tenant_id, brand_id) DO UPDATE SET sender_name = $3, reply_address = $4, send_from_reply_address = $5, locale = $6,
			second_person_required = $7, updated_by = $8, reason = $9, evidence_id = $10, verified_at = $11, verified_by = $12,
			code_hash = CASE WHEN $11::timestamptz IS NULL THEN '' ELSE m.code_hash END, version = m.version + 1, updated_at = NOW()
			WHERE m.version = $13
		RETURNING version`, s.TenantID, s.BrandID, s.SenderName, s.ReplyAddress, s.SendFromReply, s.Locale, s.SecondPerson,
		s.UpdatedBy, s.Reason, s.EvidenceID, s.VerifiedAt, s.VerifiedBy, s.Version).Scan(&s.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("%w: it was changed meanwhile, read it again", message.ErrConflict)
	}
	return err
}

func (r *messageRepository) SaveCode(ctx context.Context, s *message.Settings, hash string, at time.Time) error {
	return r.changed(ctx, "message sender code", `UPDATE customer.message_settings SET code_hash = $4, code_sent_at = $5, code_attempts = 0
		WHERE tenant_id = $1::uuid AND brand_id = $2::uuid AND version = $3`, s.TenantID, s.BrandID, s.Version, hash, at)
}

func (r *messageRepository) UseCodeAttempt(ctx context.Context, tenantID, brandID string, now time.Time) (string, error) {
	var hash string
	err := r.q(ctx).QueryRow(ctx, `UPDATE customer.message_settings SET code_attempts = code_attempts + 1
		WHERE tenant_id = $1::uuid AND brand_id = $2::uuid AND code_hash <> '' AND code_attempts < $3 AND code_sent_at > $4
		RETURNING code_hash`, tenantID, brandID, emailcode.Attempts, now.Add(-emailcode.Lifetime)).Scan(&hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return hash, err
}

func (r *messageRepository) MarkVerified(ctx context.Context, s *message.Settings, hash, actor, evidenceID string, at time.Time) error {
	return r.changed(ctx, "message sender verified", `UPDATE customer.message_settings SET verified_at = $4, verified_by = $5, evidence_id = $6,
			code_hash = '', version = version + 1, updated_at = NOW()
		WHERE tenant_id = $1::uuid AND brand_id = $2::uuid AND code_hash = $3`, s.TenantID, s.BrandID, hash, at, actor, evidenceID)
}

// ─── Wording ─────────────────────────────────────────────────────────────────

const templateColumns = `template_id::text, tenant_id::text, brand_id::text, kind, channel, locale, template_version, subject, body, status,
	created_by, created_at, tested_by, tested_at, decided_by, decided_at, decision_note, evidence_id`

func scanTemplate(row pgx.Row) (*message.Template, error) {
	var t message.Template
	return &t, row.Scan(&t.ID, &t.TenantID, &t.BrandID, &t.Kind, &t.Channel, &t.Locale, &t.Version, &t.Subject, &t.Body, &t.Status,
		&t.CreatedBy, &t.CreatedAt, &t.TestedBy, &t.TestedAt, &t.DecidedBy, &t.DecidedAt, &t.Note, &t.EvidenceID)
}

func (r *messageRepository) AddTemplate(ctx context.Context, t *message.Template) error {
	// Two people adding at once would take the same version number.
	if _, err := r.q(ctx).Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
		"message_template:"+t.TenantID+t.BrandID+t.Kind+t.Channel+t.Locale); err != nil {
		return err
	}
	return r.q(ctx).QueryRow(ctx, `INSERT INTO customer.message_templates (tenant_id, brand_id, kind, channel, locale, template_version, subject, body, created_by)
		SELECT $1::uuid, $2::uuid, $3::varchar, $4::varchar, $5::varchar, COALESCE(MAX(template_version), 0) + 1, $6::varchar, $7::text, $8::varchar
		  FROM customer.message_templates
		 WHERE tenant_id = $1::uuid AND brand_id = $2::uuid AND kind = $3::varchar AND channel = $4::varchar AND locale = $5::varchar
		RETURNING template_id::text, template_version, status, created_at`,
		t.TenantID, t.BrandID, t.Kind, t.Channel, t.Locale, t.Subject, t.Body, t.CreatedBy).Scan(&t.ID, &t.Version, &t.Status, &t.CreatedAt)
}

func (r *messageRepository) Template(ctx context.Context, tenantID, id string, lock bool) (*message.Template, error) {
	return found(one(r.q(ctx).QueryRow(ctx, `SELECT `+templateColumns+` FROM customer.message_templates
		WHERE tenant_id = $1::uuid AND template_id = $2::uuid`+forUpdate(lock), tenantID, id), scanTemplate))
}

func (r *messageRepository) Templates(ctx context.Context, tenantID string, f message.Filter) ([]message.Template, error) {
	rows, err := r.q(ctx).Query(ctx, `SELECT `+templateColumns+` FROM customer.message_templates
		WHERE tenant_id = $1::uuid AND ($2 = '' OR brand_id::text = $2) AND ($3 = '' OR kind = $3) AND ($4 = '' OR status = $4)
		ORDER BY brand_id, kind, locale, template_version DESC LIMIT $5 OFFSET $6`, tenantID, f.BrandID, f.Kind, f.Status, f.Limit, f.Offset)
	return many(rows, err, scanTemplate)
}

func (r *messageRepository) InForce(ctx context.Context, tenantID, brandID, kind, locale string) (*message.Template, error) {
	return one(r.q(ctx).QueryRow(ctx, `SELECT `+templateColumns+` FROM customer.message_templates
		WHERE tenant_id = $1::uuid AND brand_id = $2::uuid AND kind = $3 AND locale = $4 AND channel = 'EMAIL' AND status = 'APPROVED'`,
		tenantID, brandID, kind, locale), scanTemplate)
}

func (r *messageRepository) SaveTemplate(ctx context.Context, t *message.Template) error {
	return r.changed(ctx, "message template", `UPDATE customer.message_templates SET status = $3, tested_by = $4, tested_at = $5, decided_by = $6,
			decided_at = $7, decision_note = $8, evidence_id = $9, updated_at = NOW()
		WHERE tenant_id = $1::uuid AND template_id = $2::uuid`,
		t.TenantID, t.ID, t.Status, t.TestedBy, t.TestedAt, t.DecidedBy, t.DecidedAt, t.Note, t.EvidenceID)
}

// ─── Messages ────────────────────────────────────────────────────────────────

func (r *messageRepository) Target(ctx context.Context, tenantID, brandID, accountID string) (*message.Target, error) {
	t, err := one(r.q(ctx).QueryRow(ctx, `SELECT c.customer_id::text, c.erased_at IS NOT NULL,
			`+accountLocked("a.tenant_id", "a.account_id")+` OR EXISTS (
				SELECT 1 FROM customer.line_alert_holds h JOIN customer.line_protections p ON p.protection_id = h.protection_id
				 WHERE p.tenant_id = a.tenant_id AND p.account_id = a.account_id AND h.status = 'ACTIVE' AND h.deleted_at IS NULL),
			COALESCE(m.pii_token::text, ''), COALESCE(m.masked_value, ''), c.preferred_locale
		FROM customer.accounts a
		JOIN customer.customers c ON c.customer_id = a.customer_id AND c.tenant_id = a.tenant_id
		LEFT JOIN customer.contact_methods m ON m.party_id = c.party_id AND m.tenant_id = a.tenant_id AND m.contact_type = 'EMAIL'
			AND m.status = 'ACTIVE' AND m.is_verified AND m.pii_token IS NOT NULL
		WHERE a.tenant_id = $1::uuid AND a.brand_id = $2::uuid AND a.account_id = $3::uuid`, tenantID, brandID, accountID),
		func(row pgx.Row) (*message.Target, error) {
			var t message.Target
			return &t, row.Scan(&t.CustomerID, &t.Erased, &t.Withheld, &t.EmailToken, &t.Masked, &t.Locale)
		})
	return found(t, err)
}

const messageColumns = `message_id::text, tenant_id::text, brand_id::text, account_id::text, customer_id::text, kind, channel, reference,
	requested_by, facts, status, reason, COALESCE(template_id::text, ''), sender_name, masked_recipient, provider_reference, attempts,
	next_attempt_at, accepted_at, resent_by, resend_reason, created_at, updated_at`

func scanMessage(row pgx.Row) (*message.Message, error) {
	var m message.Message
	var facts []byte
	if err := row.Scan(&m.ID, &m.TenantID, &m.BrandID, &m.AccountID, &m.CustomerID, &m.Kind, &m.Channel, &m.Reference, &m.RequestedBy,
		&facts, &m.Status, &m.Reason, &m.TemplateID, &m.SenderName, &m.Recipient, &m.ProviderRef, &m.Attempts, &m.NextAttempt, &m.AcceptedAt,
		&m.ResentBy, &m.ResendWhy, &m.CreatedAt, &m.UpdatedAt); err != nil {
		return nil, err
	}
	return &m, json.Unmarshal(facts, &m.Facts)
}

func (r *messageRepository) Add(ctx context.Context, m *message.Message) (bool, error) {
	facts, err := json.Marshal(m.Facts)
	if err != nil {
		return false, err
	}
	err = r.q(ctx).QueryRow(ctx, `INSERT INTO customer.messages (tenant_id, brand_id, account_id, customer_id, kind, channel, reference,
			requested_by, facts, status, reason, next_attempt_at)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5, $6, $7, $8, $9::jsonb, $10, $11, $12)
		ON CONFLICT (tenant_id, reference) DO NOTHING RETURNING message_id::text, created_at, updated_at`,
		m.TenantID, m.BrandID, m.AccountID, m.CustomerID, m.Kind, m.Channel, m.Reference, m.RequestedBy, string(facts), m.Status, m.Reason,
		m.NextAttempt).Scan(&m.ID, &m.CreatedAt, &m.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (r *messageRepository) ByReference(ctx context.Context, tenantID, reference string) (*message.Message, error) {
	return found(one(r.q(ctx).QueryRow(ctx, `SELECT `+messageColumns+` FROM customer.messages
		WHERE tenant_id = $1::uuid AND reference = $2 FOR UPDATE`, tenantID, reference), scanMessage))
}

func (r *messageRepository) Message(ctx context.Context, tenantID, id string, lock bool) (*message.Message, error) {
	return found(one(r.q(ctx).QueryRow(ctx, `SELECT `+messageColumns+` FROM customer.messages
		WHERE tenant_id = $1::uuid AND message_id = $2::uuid`+forUpdate(lock), tenantID, id), scanMessage))
}

func (r *messageRepository) Messages(ctx context.Context, tenantID string, f message.Filter) ([]message.Message, error) {
	rows, err := r.q(ctx).Query(ctx, `SELECT `+messageColumns+` FROM customer.messages
		WHERE tenant_id = $1::uuid AND ($2 = '' OR brand_id::text = $2) AND ($3 = '' OR account_id::text = $3) AND ($4 = '' OR kind = $4)
		  AND ($5 = '' OR status = $5)
		ORDER BY created_at DESC, message_id LIMIT $6 OFFSET $7`, tenantID, f.BrandID, f.AccountID, f.Kind, f.Status, f.Limit, f.Offset)
	return many(rows, err, scanMessage)
}

func (r *messageRepository) Save(ctx context.Context, m *message.Message) error {
	facts, err := json.Marshal(m.Facts)
	if err != nil {
		return err
	}
	return r.changed(ctx, "message", `UPDATE customer.messages SET facts = $3::jsonb, status = $4, reason = $5, template_id = NULLIF($6, '')::uuid,
			sender_name = $7, masked_recipient = $8, provider_reference = $9, attempts = $10, next_attempt_at = $11, accepted_at = $12,
			resent_by = $13, resend_reason = $14, updated_at = NOW()
		WHERE tenant_id = $1::uuid AND message_id = $2::uuid`, m.TenantID, m.ID, string(facts), m.Status, m.Reason, m.TemplateID, m.SenderName,
		m.Recipient, m.ProviderRef, m.Attempts, m.NextAttempt, m.AcceptedAt, m.ResentBy, m.ResendWhy)
}

func (r *messageRepository) Claim(ctx context.Context, now time.Time) (*message.Message, error) {
	return one(r.q(ctx).QueryRow(ctx, `UPDATE customer.messages SET status = 'SENDING', attempts = attempts + 1, claimed_at = $1, updated_at = NOW()
		WHERE message_id = (SELECT message_id FROM customer.messages WHERE status = 'QUEUED' AND next_attempt_at <= $1
			ORDER BY next_attempt_at LIMIT 1 FOR UPDATE SKIP LOCKED)
		RETURNING `+messageColumns, now), scanMessage)
}

func (r *messageRepository) Interrupted(ctx context.Context, before time.Time) (*message.Message, error) {
	return one(r.q(ctx).QueryRow(ctx, `SELECT `+messageColumns+` FROM customer.messages
		WHERE status = 'SENDING' AND claimed_at < $1 ORDER BY claimed_at LIMIT 1 FOR UPDATE SKIP LOCKED`, before), scanMessage)
}

func (r *messageRepository) AddAttempt(ctx context.Context, m *message.Message, a message.Attempt) error {
	_, err := r.q(ctx).Exec(ctx, `INSERT INTO customer.message_attempts (tenant_id, message_id, template_id, masked_recipient, provider_reference,
			outcome, reason, resent_by, resend_reason, created_at)
		VALUES ($1::uuid, $2::uuid, NULLIF($3, '')::uuid, $4, $5, $6, $7, $8, $9, $10)`, m.TenantID, m.ID, a.TemplateID, a.Recipient, a.ProviderRef,
		a.Outcome, a.Reason, a.ResentBy, a.ResendWhy, a.At)
	return err
}

func (r *messageRepository) Attempts(ctx context.Context, tenantID, messageID string) ([]message.Attempt, error) {
	rows, err := r.q(ctx).Query(ctx, `SELECT outcome, reason, COALESCE(template_id::text, ''), masked_recipient, provider_reference, resent_by,
			resend_reason, created_at
		FROM customer.message_attempts WHERE tenant_id = $1::uuid AND message_id = $2::uuid ORDER BY created_at`, tenantID, messageID)
	return many(rows, err, func(row pgx.Row) (*message.Attempt, error) {
		var a message.Attempt
		return &a, row.Scan(&a.Outcome, &a.Reason, &a.TemplateID, &a.Recipient, &a.ProviderRef, &a.ResentBy, &a.ResendWhy, &a.At)
	})
}
