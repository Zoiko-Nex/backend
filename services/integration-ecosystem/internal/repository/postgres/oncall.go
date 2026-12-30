package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/integration-ecosystem/internal/domain/oncall"
)

type oncallRepository struct{ pool *pgxpool.Pool }

// NewOnCallRepository stores the on-call rota and its pages (000041).
func NewOnCallRepository(pool *pgxpool.Pool) oncall.Repository {
	return &oncallRepository{pool: pool}
}

const oncallActor = "on-call-checker"

// locked runs f in a transaction that holds the tenant's rota lock, so checks
// such as "nobody else has this time" stay true until the write.
func (r *oncallRepository) locked(ctx context.Context, tenantID string, f func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "oncall:"+tenantID); err != nil {
			return fmt.Errorf("on-call lock: %w", err)
		}
		return f(tx)
	})
}

func (r *oncallRepository) Settings(ctx context.Context, tenantID string) (oncall.Settings, error) {
	s := oncall.Settings{TenantID: tenantID}
	err := r.pool.QueryRow(ctx, `SELECT enabled, enabled_at, team_name, page_severities, ack_minutes,
		COALESCE(recovery_contact_id::text, ''), reason, version, COALESCE(updated_by, '')
		FROM integration.oncall_settings WHERE tenant_id = $1::uuid`, tenantID).
		Scan(&s.Enabled, &s.EnabledAt, &s.TeamName, &s.Severities, &s.AckMinutes, &s.RecoveryContactID, &s.Reason, &s.Version, &s.UpdatedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return s, oncall.ErrNotFound
	}
	if err != nil {
		return s, fmt.Errorf("read on-call settings: %w", err)
	}
	return s, nil
}

// PutSettings creates at version 0 and otherwise changes the version read.
// Switching on starts from that moment: incidents already open are not sent.
func (r *oncallRepository) PutSettings(ctx context.Context, s oncall.Settings, actor string) error {
	tag, err := r.pool.Exec(ctx, `INSERT INTO integration.oncall_settings AS o
		(tenant_id, enabled, enabled_at, team_name, page_severities, ack_minutes, recovery_contact_id, reason, created_by, updated_by)
		SELECT $1::uuid, $2, CASE WHEN $2 THEN now() END, $3, $4, $5, NULLIF($6,'')::uuid, $7, $8, $8 WHERE $9 = 0
		ON CONFLICT (tenant_id) DO NOTHING`,
		s.TenantID, s.Enabled, s.TeamName, s.Severities, s.AckMinutes, s.RecoveryContactID, s.Reason, actor, s.Version)
	if err == nil && tag.RowsAffected() == 0 {
		tag, err = r.pool.Exec(ctx, `UPDATE integration.oncall_settings
			SET enabled_at = CASE WHEN $2 AND NOT enabled THEN now() ELSE enabled_at END, enabled = $2,
			    team_name = $3, page_severities = $4, ack_minutes = $5, recovery_contact_id = NULLIF($6,'')::uuid,
			    reason = $7, updated_by = $8, updated_at = now(), version = version + 1
			WHERE tenant_id = $1::uuid AND version = $9`,
			s.TenantID, s.Enabled, s.TeamName, s.Severities, s.AckMinutes, s.RecoveryContactID, s.Reason, actor, s.Version)
	}
	if err != nil {
		return fmt.Errorf("store on-call settings: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return oncall.ErrConflict
	}
	return nil
}

func (r *oncallRepository) Contacts(ctx context.Context, tenantID string) ([]oncall.Contact, error) {
	rows, err := r.pool.Query(ctx, `SELECT contact_id::text, name, phone, email, phone_confirmed_at, email_confirmed_at, version
		FROM integration.oncall_contacts WHERE tenant_id = $1::uuid AND deleted_at IS NULL ORDER BY name, contact_id`, tenantID)
	if err != nil {
		return nil, fmt.Errorf("read on-call people: %w", err)
	}
	defer rows.Close()
	out := []oncall.Contact{}
	for rows.Next() {
		var c oncall.Contact
		if err := rows.Scan(&c.ContactID, &c.Name, &c.Phone, &c.Email, &c.PhoneConfirmedAt, &c.EmailConfirmedAt, &c.Version); err != nil {
			return nil, fmt.Errorf("read on-call people: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (r *oncallRepository) AddContact(ctx context.Context, tenantID string, c oncall.Contact, actor string) (string, error) {
	var id string
	err := r.pool.QueryRow(ctx, `INSERT INTO integration.oncall_contacts (tenant_id, name, phone, email, created_by, updated_by)
		VALUES ($1::uuid, $2, $3, $4, $5, $5) RETURNING contact_id::text`, tenantID, c.Name, c.Phone, c.Email, actor).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("add on-call person: %w", err)
	}
	return id, nil
}

// ChangeContact keeps a confirmation only while its address stays the same.
func (r *oncallRepository) ChangeContact(ctx context.Context, tenantID string, c oncall.Contact, actor string) error {
	tag, err := r.pool.Exec(ctx, `UPDATE integration.oncall_contacts
		SET phone_confirmed_at = CASE WHEN phone = $4 THEN phone_confirmed_at END,
		    email_confirmed_at = CASE WHEN email = $5 THEN email_confirmed_at END,
		    code_channel = NULL, code_hash = NULL,
		    name = $3, phone = $4, email = $5, updated_by = $6, updated_at = now(), version = version + 1
		WHERE tenant_id = $1::uuid AND contact_id = $2::uuid AND version = $7 AND deleted_at IS NULL`,
		tenantID, c.ContactID, c.Name, c.Phone, c.Email, actor, c.Version)
	if err != nil {
		return fmt.Errorf("change on-call person: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return oncall.ErrConflict
	}
	return nil
}

func (r *oncallRepository) RemoveContact(ctx context.Context, tenantID, contactID, actor string) error {
	return r.locked(ctx, tenantID, func(tx pgx.Tx) error {
		var used bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM integration.oncall_shifts
				WHERE tenant_id = $1::uuid AND contact_id = $2::uuid AND deleted_at IS NULL AND ends_at > now())
			OR EXISTS (SELECT 1 FROM integration.oncall_settings WHERE tenant_id = $1::uuid AND recovery_contact_id = $2::uuid)`,
			tenantID, contactID).Scan(&used); err != nil {
			return fmt.Errorf("remove on-call person: %w", err)
		}
		if used {
			return oncall.ErrInUse
		}
		tag, err := tx.Exec(ctx, `UPDATE integration.oncall_contacts
			SET phone = '', email = '', phone_confirmed_at = NULL, email_confirmed_at = NULL, code_channel = NULL, code_hash = NULL,
			    status = 'REMOVED', deleted_at = now(), deleted_by = $3, updated_by = $3, updated_at = now(), version = version + 1
			WHERE tenant_id = $1::uuid AND contact_id = $2::uuid AND deleted_at IS NULL`, tenantID, contactID, actor)
		if err != nil {
			return fmt.Errorf("remove on-call person: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return oncall.ErrNotFound
		}
		return nil
	})
}

// SetCode stores a new code for the address it is about to be sent to.
func (r *oncallRepository) SetCode(ctx context.Context, tenantID, contactID, channel, address, hash string) error {
	tag, err := r.pool.Exec(ctx, `UPDATE integration.oncall_contacts
		SET code_channel = $3::varchar, code_hash = $4, code_sent_at = now(), code_attempts = 0
		WHERE tenant_id = $1::uuid AND contact_id = $2::uuid AND deleted_at IS NULL
		  AND $5 = CASE WHEN $3::varchar = 'SMS' THEN phone ELSE email END
		  AND (code_sent_at IS NULL OR code_sent_at < now() - make_interval(secs => $6))`,
		tenantID, contactID, channel, hash, address, oncall.CodeEvery.Seconds())
	if err != nil {
		return fmt.Errorf("store on-call code: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return oncall.ErrTooSoon
	}
	return nil
}

// Confirm counts the attempt before it compares, so guesses run out.
func (r *oncallRepository) Confirm(ctx context.Context, tenantID, contactID, channel, hash string) error {
	var right bool
	err := r.pool.QueryRow(ctx, `UPDATE integration.oncall_contacts
		SET code_attempts = code_attempts + 1,
		    phone_confirmed_at = CASE WHEN code_hash = $4 AND $3::varchar = 'SMS' THEN now() ELSE phone_confirmed_at END,
		    email_confirmed_at = CASE WHEN code_hash = $4 AND $3::varchar = 'EMAIL' THEN now() ELSE email_confirmed_at END,
		    code_channel = CASE WHEN code_hash = $4 THEN NULL ELSE code_channel END,
		    version = version + 1, updated_at = now()
		WHERE tenant_id = $1::uuid AND contact_id = $2::uuid AND deleted_at IS NULL AND code_channel = $3::varchar
		  AND code_attempts < $5 AND code_sent_at > now() - make_interval(secs => $6)
		RETURNING code_channel IS NULL`,
		tenantID, contactID, channel, hash, oncall.CodeAttempts, oncall.CodeLife.Seconds()).Scan(&right)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("confirm on-call contact: %w", err)
	}
	if !right {
		return oncall.ErrCode
	}
	return nil
}

func (r *oncallRepository) Shifts(ctx context.Context, tenantID string, from, to time.Time) ([]oncall.Shift, error) {
	rows, err := r.pool.Query(ctx, `SELECT shift_id::text, level, contact_id::text, starts_at, ends_at
		FROM integration.oncall_shifts
		WHERE tenant_id = $1::uuid AND deleted_at IS NULL AND ends_at > $2 AND starts_at < $3
		ORDER BY starts_at, level`, tenantID, from, to)
	if err != nil {
		return nil, fmt.Errorf("read shifts: %w", err)
	}
	defer rows.Close()
	out := []oncall.Shift{}
	for rows.Next() {
		var s oncall.Shift
		if err := rows.Scan(&s.ShiftID, &s.Level, &s.ContactID, &s.StartsAt, &s.EndsAt); err != nil {
			return nil, fmt.Errorf("read shifts: %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (r *oncallRepository) AddShifts(ctx context.Context, tenantID string, shifts []oncall.Shift, actor string) error {
	return r.locked(ctx, tenantID, func(tx pgx.Tx) error {
		for _, s := range shifts {
			tag, err := tx.Exec(ctx, `INSERT INTO integration.oncall_shifts (tenant_id, level, contact_id, starts_at, ends_at, created_by, updated_by)
				SELECT $1::uuid, $2::smallint, c.contact_id, $4::timestamptz, $5::timestamptz, $6, $6
				  FROM integration.oncall_contacts c
				 WHERE c.tenant_id = $1::uuid AND c.contact_id = $3::uuid AND c.deleted_at IS NULL
				   AND NOT EXISTS (SELECT 1 FROM integration.oncall_shifts o
				        WHERE o.tenant_id = $1::uuid AND o.level = $2::smallint AND o.deleted_at IS NULL
				          AND o.starts_at < $5::timestamptz AND o.ends_at > $4::timestamptz)`,
				tenantID, s.Level, s.ContactID, s.StartsAt, s.EndsAt, actor)
			if err != nil {
				return fmt.Errorf("add shift: %w", err)
			}
			if tag.RowsAffected() == 0 {
				return oncall.ErrOverlap
			}
		}
		return nil
	})
}

// EndShift removes a shift that has not started and ends one that has, so the
// record of who was on duty stays.
func (r *oncallRepository) EndShift(ctx context.Context, tenantID, shiftID, actor string) error {
	tag, err := r.pool.Exec(ctx, `UPDATE integration.oncall_shifts
		SET deleted_at = CASE WHEN starts_at >= now() THEN now() END,
		    deleted_by = CASE WHEN starts_at >= now() THEN $3::varchar END,
		    ends_at    = CASE WHEN starts_at >= now() THEN ends_at ELSE now() END,
		    updated_by = $3::varchar, updated_at = now(), version = version + 1
		WHERE tenant_id = $1::uuid AND shift_id = $2::uuid AND deleted_at IS NULL AND ends_at > now()`, tenantID, shiftID, actor)
	if err != nil {
		return fmt.Errorf("end shift: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return oncall.ErrNotFound
	}
	return nil
}

func (r *oncallRepository) LastRun(ctx context.Context) (*time.Time, error) {
	var at *time.Time
	if err := r.pool.QueryRow(ctx, `SELECT max(last_run_at) FROM integration.oncall_heartbeat`).Scan(&at); err != nil {
		return nil, fmt.Errorf("read on-call heartbeat: %w", err)
	}
	return at, nil
}

func (r *oncallRepository) Page(ctx context.Context, tenantID, incidentID string) (*oncall.Page, error) {
	var p oncall.Page
	var id string
	err := r.pool.QueryRow(ctx, `SELECT page_id::text, status, step, CASE WHEN status = 'PAGING' THEN next_at END,
		COALESCE(acknowledged_by, ''), acknowledged_at
		FROM integration.oncall_pages WHERE tenant_id = $1::uuid AND incident_id = $2::uuid`, tenantID, incidentID).
		Scan(&id, &p.Status, &p.Step, &p.NextAt, &p.AcknowledgedBy, &p.AcknowledgedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, oncall.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read page: %w", err)
	}
	rows, err := r.pool.Query(ctx, `SELECT m.step, c.name, m.channel, m.status, COALESCE(m.detail, ''), m.created_at, m.sent_at
		FROM integration.oncall_messages m JOIN integration.oncall_contacts c ON c.contact_id = m.contact_id
		WHERE m.tenant_id = $1::uuid AND m.page_id = $2::uuid ORDER BY m.created_at, m.step, c.name, m.channel`, tenantID, id)
	if err != nil {
		return nil, fmt.Errorf("read page messages: %w", err)
	}
	defer rows.Close()
	p.Messages = []oncall.Message{}
	for rows.Next() {
		var m oncall.Message
		if err := rows.Scan(&m.Step, &m.Name, &m.Channel, &m.Status, &m.Detail, &m.CreatedAt, &m.SentAt); err != nil {
			return nil, fmt.Errorf("read page messages: %w", err)
		}
		p.Messages = append(p.Messages, m)
	}
	return &p, rows.Err()
}

func (r *oncallRepository) Beat(ctx context.Context) error {
	return r.exec(ctx, "record heartbeat", `INSERT INTO integration.oncall_heartbeat (singleton, last_run_at) VALUES (TRUE, now())
		ON CONFLICT (singleton) DO UPDATE SET last_run_at = now()`)
}

func (r *oncallRepository) exec(ctx context.Context, what, sql string, args ...any) error {
	if _, err := r.pool.Exec(ctx, sql, args...); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

func (r *oncallRepository) EnabledTenants(ctx context.Context) ([]string, error) {
	rows, err := r.pool.Query(ctx, `SELECT tenant_id::text FROM integration.oncall_settings WHERE enabled`)
	if err != nil {
		return nil, fmt.Errorf("read on-call tenants: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// OpenPages starts a page for each incident opened since its tenant switched
// on-call on, once.
func (r *oncallRepository) OpenPages(ctx context.Context) (int64, error) {
	tag, err := r.pool.Exec(ctx, `INSERT INTO integration.oncall_pages (tenant_id, incident_id, created_by)
		SELECT i.tenant_id, i.incident_id, $1
		  FROM integration.incidents i JOIN integration.oncall_settings s ON s.tenant_id = i.tenant_id
		 WHERE s.enabled AND i.status = 'OPEN' AND i.severity = ANY(s.page_severities) AND i.created_at >= s.enabled_at
		   AND NOT EXISTS (SELECT 1 FROM integration.oncall_pages p WHERE p.incident_id = i.incident_id)
		ON CONFLICT (incident_id) DO NOTHING`, oncallActor)
	if err != nil {
		return 0, fmt.Errorf("open pages: %w", err)
	}
	return tag.RowsAffected(), nil
}

// Acknowledge stops the pages whose incident somebody took or resolved.
func (r *oncallRepository) Acknowledge(ctx context.Context) error {
	return r.exec(ctx, "acknowledge pages", `UPDATE integration.oncall_pages p
		SET status = 'ACKNOWLEDGED', acknowledged_by = COALESCE(i.owner, i.updated_by), acknowledged_at = COALESCE(i.updated_at, now()),
		    updated_by = $1, updated_at = now(), version = p.version + 1
		FROM integration.incidents i
		WHERE i.incident_id = p.incident_id AND i.tenant_id = p.tenant_id AND p.status = 'PAGING' AND i.status <> 'OPEN'`, oncallActor)
}

// HurryFailed makes the next step due when no message of the current one can
// arrive. Only while there is another level: after that everybody has been
// told already, and hurrying would repeat a broken send without a pause.
func (r *oncallRepository) HurryFailed(ctx context.Context) error {
	return r.exec(ctx, "hurry failed pages", `UPDATE integration.oncall_pages p
		SET next_at = now(), updated_by = $1, updated_at = now(), version = p.version + 1
		WHERE p.status = 'PAGING' AND p.step BETWEEN 1 AND $2 AND p.next_at > now()
		  AND EXISTS (SELECT 1 FROM integration.oncall_messages m WHERE m.tenant_id = p.tenant_id AND m.page_id = p.page_id AND m.step = p.step)
		  AND NOT EXISTS (SELECT 1 FROM integration.oncall_messages m WHERE m.tenant_id = p.tenant_id AND m.page_id = p.page_id
		        AND m.step = p.step AND m.status NOT IN ('FAILED','UNKNOWN'))`, oncallActor, oncall.Levels)
}

func (r *oncallRepository) DuePages(ctx context.Context, limit int) ([]oncall.Due, error) {
	rows, err := r.pool.Query(ctx, `SELECT p.page_id::text, p.tenant_id::text, p.incident_id::text, p.step
		FROM integration.oncall_pages p JOIN integration.oncall_settings s ON s.tenant_id = p.tenant_id
		WHERE s.enabled AND p.status = 'PAGING' AND p.next_at <= now() ORDER BY p.next_at LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("read due pages: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (oncall.Due, error) {
		var d oncall.Due
		err := row.Scan(&d.PageID, &d.TenantID, &d.IncidentID, &d.Step)
		return d, err
	})
}

func (r *oncallRepository) Step(ctx context.Context, d oncall.Due, to int, wait time.Duration, contacts []oncall.Contact, working []string) (bool, error) {
	moved := false
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE integration.oncall_pages p
			SET step = $4, next_at = now() + make_interval(secs => $5), updated_by = $6, updated_at = now(), version = p.version + 1
			WHERE p.tenant_id = $1::uuid AND p.page_id = $2::uuid AND p.step = $3 AND p.status = 'PAGING' AND p.next_at <= now()
			  AND EXISTS (SELECT 1 FROM integration.incidents i WHERE i.tenant_id = p.tenant_id AND i.incident_id = p.incident_id AND i.status = 'OPEN')`,
			d.TenantID, d.PageID, d.Step, to, wait.Seconds(), oncallActor)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		moved = true
		for _, c := range contacts {
			for _, ch := range c.Channels(working) {
				if _, err := tx.Exec(ctx, `INSERT INTO integration.oncall_messages (tenant_id, page_id, step, contact_id, channel, created_by)
					VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5, $6)`, d.TenantID, d.PageID, to, c.ContactID, ch, oncallActor); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("move page on: %w", err)
	}
	return moved, nil
}

func (r *oncallRepository) Claim(ctx context.Context, limit int) ([]oncall.Outgoing, error) {
	rows, err := r.pool.Query(ctx, `WITH taken AS (
			UPDATE integration.oncall_messages SET status = 'SENDING', updated_by = $2, updated_at = now(), version = version + 1
			WHERE message_id IN (SELECT message_id FROM integration.oncall_messages WHERE status = 'PENDING'
				ORDER BY created_at LIMIT $1 FOR UPDATE SKIP LOCKED)
			RETURNING message_id, tenant_id, page_id, step, contact_id, channel)
		SELECT t.message_id::text, t.tenant_id::text, t.channel, t.step, c.name, c.phone, c.email,
		       s.team_name, s.ack_minutes, COALESCE(rc.name, ''), i.severity, i.title, i.description, i.created_at
		  FROM taken t
		  JOIN integration.oncall_pages p ON p.page_id = t.page_id AND p.tenant_id = t.tenant_id
		  JOIN integration.incidents i ON i.incident_id = p.incident_id AND i.tenant_id = t.tenant_id
		  JOIN integration.oncall_contacts c ON c.contact_id = t.contact_id AND c.tenant_id = t.tenant_id
		  JOIN integration.oncall_settings s ON s.tenant_id = t.tenant_id
		  LEFT JOIN integration.oncall_contacts rc ON rc.contact_id = s.recovery_contact_id AND rc.tenant_id = t.tenant_id`, limit, oncallActor)
	if err != nil {
		return nil, fmt.Errorf("claim on-call messages: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (oncall.Outgoing, error) {
		var m oncall.Outgoing
		err := row.Scan(&m.MessageID, &m.TenantID, &m.Channel, &m.Step, &m.Contact.Name, &m.Contact.Phone, &m.Contact.Email,
			&m.Settings.TeamName, &m.Settings.AckMinutes, &m.RecoveryName, &m.Severity, &m.Title, &m.Description, &m.OpenedAt)
		return m, err
	})
}

func (r *oncallRepository) Finish(ctx context.Context, tenantID, messageID, status, providerRef, detail string) error {
	return r.exec(ctx, "finish on-call message", `UPDATE integration.oncall_messages
		SET status = $3::varchar, provider_ref = NULLIF($4, ''), detail = NULLIF($5, ''),
		    sent_at = CASE WHEN $3::varchar = 'SENT' THEN now() ELSE sent_at END,
		    updated_by = $6, updated_at = now(), version = version + 1
		WHERE tenant_id = $1::uuid AND message_id = $2::uuid AND status = 'SENDING'`,
		tenantID, messageID, status, providerRef, cut500(detail), oncallActor)
}

func (r *oncallRepository) Abandon(ctx context.Context, before time.Time) error {
	return r.exec(ctx, "abandon on-call messages", `UPDATE integration.oncall_messages
		SET status = 'UNKNOWN', detail = 'the server stopped while sending', updated_by = $2, updated_at = now(), version = version + 1
		WHERE status = 'SENDING' AND updated_at < $1`, before, oncallActor)
}

// TextSenders lists working connectors that have the admin SMS values.
func (r *oncallRepository) TextSenders(ctx context.Context, tenantID string) ([]oncall.TextSender, error) {
	rows, err := r.pool.Query(ctx, `SELECT c.connector_id::text, c.brand_id::text, s.service_grade, s.language
		FROM integration.line_alert_settings s JOIN integration.connectors c ON c.connector_id = s.connector_id AND c.tenant_id = s.tenant_id
		WHERE s.tenant_id = $1::uuid AND s.deleted_at IS NULL AND c.status IN ('ACTIVE','SANDBOX') ORDER BY c.connector_id`, tenantID)
	if err != nil {
		return nil, fmt.Errorf("read text senders: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[oncall.TextSender])
}
