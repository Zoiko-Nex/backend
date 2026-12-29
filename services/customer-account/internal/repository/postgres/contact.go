package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/customer-account/internal/domain/contact"
	"zoikonex/customer-account/internal/domain/emailcode"
	"zoikonex/customer-account/internal/domain/ticket"
)

type contactRepository struct{ pool *pgxpool.Pool }

// NewContactRepository stores contact methods and addresses (migration 000013).
func NewContactRepository(pool *pgxpool.Pool) contact.Repository {
	return &contactRepository{pool: pool}
}

func (r *contactRepository) Lock(ctx context.Context, tenantID, customerID string) (*contact.Holder, error) {
	h := contact.Holder{TenantID: tenantID}
	err := GetQueryer(ctx, r.pool).QueryRow(ctx, `SELECT customer_id::text, party_id::text, brand_id::text, lifecycle_status, erased_at IS NOT NULL
		FROM customer.customers WHERE customer_id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`, customerID, tenantID).
		Scan(&h.CustomerID, &h.PartyID, &h.BrandID, &h.LifecycleStatus, &h.Erased)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, contact.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("lock customer: %w", err)
	}
	return &h, nil
}

func (r *contactRepository) ListMethods(ctx context.Context, h *contact.Holder) ([]contact.Method, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `SELECT contact_method_id::text, contact_type, COALESCE(masked_value, ''), is_verified,
		       verification_timestamp, status, ended_at, version, created_at, COALESCE(created_by, ''), pii_token::text,
		       COALESCE(evidence_id, ''), verification_sent_at
		  FROM customer.contact_methods
		 WHERE party_id = $1::uuid AND tenant_id = $2::uuid AND pii_token IS NOT NULL AND deleted_at IS NULL
		 ORDER BY contact_type, created_at DESC`, h.PartyID, h.TenantID)
	if err != nil {
		return nil, fmt.Errorf("contact methods: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (m contact.Method, err error) {
		err = row.Scan(&m.ID, &m.Type, &m.Masked, &m.Verified, &m.VerifiedAt, &m.Status, &m.EndedAt, &m.Version,
			&m.CreatedAt, &m.CreatedBy, &m.Token, &m.EvidenceID, &m.CodeSentAt)
		return m, err
	})
}

func (r *contactRepository) AddMethod(ctx context.Context, h *contact.Holder, m *contact.Method, actor string) error {
	return added(GetQueryer(ctx, r.pool).QueryRow(ctx, `INSERT INTO customer.contact_methods
		(contact_method_id, party_id, tenant_id, brand_id, contact_type, pii_token, masked_value, is_primary, created_by, updated_by,
		 correlation_id, source_system, evidence_id)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5, $6::uuid, $7, TRUE, $8, $8, $9, 'customer-account', $10)
		RETURNING status, version, created_at, created_by`,
		m.ID, h.PartyID, h.TenantID, h.BrandID, m.Type, m.Token, m.Masked, actor, GetCorrelationID(ctx), m.EvidenceID).
		Scan(&m.Status, &m.Version, &m.CreatedAt, &m.CreatedBy))
}

func (r *contactRepository) EndMethod(ctx context.Context, h *contact.Holder, id string, version int, actor string) error {
	return r.one(ctx, contact.ErrConflict, `UPDATE customer.contact_methods
		SET status = 'REPLACED', ended_at = NOW(), updated_at = NOW(), updated_by = $5, version = version + 1
		WHERE contact_method_id = $1::uuid AND party_id = $2::uuid AND tenant_id = $3::uuid AND version = $4 AND status = 'ACTIVE'`,
		id, h.PartyID, h.TenantID, version, actor)
}

func (r *contactRepository) SaveCode(ctx context.Context, h *contact.Holder, id, hash string, sentAt time.Time, actor string) error {
	return r.one(ctx, contact.ErrConflict, `UPDATE customer.contact_methods
		SET verification_code_hash = $4, verification_sent_at = $5, verification_expires_at = $6, verification_attempts = 0,
		    updated_at = NOW(), updated_by = $7
		WHERE contact_method_id = $1::uuid AND party_id = $2::uuid AND tenant_id = $3::uuid AND status = 'ACTIVE' AND NOT is_verified`,
		id, h.PartyID, h.TenantID, hash, sentAt, sentAt.Add(emailcode.Lifetime), actor)
}

func (r *contactRepository) UseAttempt(ctx context.Context, h *contact.Holder, id string, at time.Time) (string, error) {
	var hash string
	err := GetQueryer(ctx, r.pool).QueryRow(ctx, `UPDATE customer.contact_methods SET verification_attempts = verification_attempts + 1
		WHERE contact_method_id = $1::uuid AND party_id = $2::uuid AND tenant_id = $3::uuid AND status = 'ACTIVE' AND NOT is_verified
		  AND verification_code_hash IS NOT NULL AND verification_expires_at > $4 AND verification_attempts < $5
		RETURNING verification_code_hash`, id, h.PartyID, h.TenantID, at, emailcode.Attempts).Scan(&hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return hash, err
}

func (r *contactRepository) MarkVerified(ctx context.Context, h *contact.Holder, id, hash, evidenceID, actor string, at time.Time) error {
	return r.one(ctx, contact.ErrWrongCode, `UPDATE customer.contact_methods
		SET is_verified = TRUE, verification_timestamp = $5, verification_code_hash = NULL, evidence_id = $6,
		    updated_at = NOW(), updated_by = $7, version = version + 1
		WHERE contact_method_id = $1::uuid AND party_id = $2::uuid AND tenant_id = $3::uuid AND status = 'ACTIVE' AND verification_code_hash = $4`,
		id, h.PartyID, h.TenantID, hash, at, evidenceID, actor)
}

func (r *contactRepository) ListAddresses(ctx context.Context, h *contact.Holder) ([]contact.Address, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `SELECT address_id::text, address_type, country_code, COALESCE(state, ''), COALESCE(postal_code, ''),
		       status, ended_at, version, created_at, COALESCE(created_by, ''), pii_token::text, COALESCE(evidence_id, '')
		  FROM customer.addresses
		 WHERE party_id = $1::uuid AND tenant_id = $2::uuid AND pii_token IS NOT NULL AND deleted_at IS NULL
		 ORDER BY address_type, created_at DESC`, h.PartyID, h.TenantID)
	if err != nil {
		return nil, fmt.Errorf("addresses: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (a contact.Address, err error) {
		err = row.Scan(&a.ID, &a.Type, &a.CountryCode, &a.State, &a.PostalCode, &a.Status, &a.EndedAt, &a.Version,
			&a.CreatedAt, &a.CreatedBy, &a.Token, &a.EvidenceID)
		return a, err
	})
}

func (r *contactRepository) AddAddress(ctx context.Context, h *contact.Holder, a *contact.Address, actor string) error {
	return added(GetQueryer(ctx, r.pool).QueryRow(ctx, `INSERT INTO customer.addresses
		(address_id, party_id, tenant_id, brand_id, address_type, pii_token, country_code, state, postal_code, is_primary, created_by, updated_by,
		 correlation_id, source_system, evidence_id)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5, $6::uuid, $7, NULLIF($8, ''), NULLIF($9, ''), TRUE, $10, $10, $11, 'customer-account', $12)
		RETURNING status, version, created_at, created_by`,
		a.ID, h.PartyID, h.TenantID, h.BrandID, a.Type, a.Token, a.CountryCode, a.State, a.PostalCode, actor, GetCorrelationID(ctx), a.EvidenceID).
		Scan(&a.Status, &a.Version, &a.CreatedAt, &a.CreatedBy))
}

func (r *contactRepository) EndAddress(ctx context.Context, h *contact.Holder, id string, version int, actor string) error {
	return r.one(ctx, contact.ErrConflict, `UPDATE customer.addresses
		SET status = 'REPLACED', ended_at = NOW(), updated_at = NOW(), updated_by = $5, version = version + 1
		WHERE address_id = $1::uuid AND party_id = $2::uuid AND tenant_id = $3::uuid AND version = $4 AND status = 'ACTIVE'`,
		id, h.PartyID, h.TenantID, version, actor)
}

func (r *contactRepository) Shared(ctx context.Context, h *contact.Holder) (bool, error) {
	var shared bool
	err := GetQueryer(ctx, r.pool).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM customer.customers
		WHERE party_id = $1::uuid AND tenant_id = $3::uuid AND customer_id <> $2::uuid AND erased_at IS NULL)`, h.PartyID, h.CustomerID, h.TenantID).Scan(&shared)
	return shared, err
}

func (r *contactRepository) Tokens(ctx context.Context, h *contact.Holder) ([]string, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `
		SELECT pii_token::text FROM customer.parties WHERE party_id = $1::uuid AND tenant_id = $2::uuid AND pii_token IS NOT NULL
		UNION SELECT pii_token::text FROM customer.contact_methods WHERE party_id = $1::uuid AND tenant_id = $2::uuid AND pii_token IS NOT NULL
		UNION SELECT pii_token::text FROM customer.addresses WHERE party_id = $1::uuid AND tenant_id = $2::uuid AND pii_token IS NOT NULL`,
		h.PartyID, h.TenantID)
	if err != nil {
		return nil, fmt.Errorf("vault tokens: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (r *contactRepository) Clear(ctx context.Context, h *contact.Holder, actor string) error {
	db := GetQueryer(ctx, r.pool)
	if _, err := db.Exec(ctx, `UPDATE customer.parties SET masked_name = NULL WHERE party_id = $1::uuid AND tenant_id = $2::uuid`, h.PartyID, h.TenantID); err != nil {
		return fmt.Errorf("clear masked name: %w", err)
	}
	if _, err := db.Exec(ctx, `UPDATE customer.contact_methods SET status = 'ERASED', contact_value = NULL, masked_value = NULL,
		verification_code_hash = NULL, ended_at = COALESCE(ended_at, NOW()), updated_at = NOW(), updated_by = $3, version = version + 1
		WHERE party_id = $1::uuid AND tenant_id = $2::uuid`, h.PartyID, h.TenantID, actor); err != nil {
		return fmt.Errorf("clear contact methods: %w", err)
	}
	if _, err := db.Exec(ctx, `UPDATE customer.addresses SET status = 'ERASED', address_line_1 = NULL, address_line_2 = NULL, city = NULL,
		postal_code = NULL, ended_at = COALESCE(ended_at, NOW()), updated_at = NOW(), updated_by = $3, version = version + 1
		WHERE party_id = $1::uuid AND tenant_id = $2::uuid`, h.PartyID, h.TenantID, actor); err != nil {
		return fmt.Errorf("clear addresses: %w", err)
	}
	if _, err := db.Exec(ctx, `WITH mine AS (UPDATE customer.messages m SET masked_recipient = '', updated_at = NOW()
			FROM customer.customers c WHERE c.customer_id = m.customer_id AND c.party_id = $1::uuid AND m.tenant_id = $2::uuid RETURNING m.message_id)
		UPDATE customer.message_attempts a SET masked_recipient = '' FROM mine WHERE a.message_id = mine.message_id AND a.tenant_id = $2::uuid`,
		h.PartyID, h.TenantID); err != nil {
		return fmt.Errorf("clear message recipients: %w", err)
	}
	for what, query := range map[string]string{
		"ticket subjects": `UPDATE customer.tickets x SET subject = $3, line_label = '', updated_at = NOW(), version = x.version + 1 FROM customer.customers c
			WHERE c.customer_id = x.customer_id AND c.party_id = $1::uuid AND x.tenant_id = $2::uuid`,
		"ticket entries": `UPDATE customer.ticket_entries e SET body = $3, removed_by = 'erasure', removed_at = NOW() FROM customer.tickets x
			JOIN customer.customers c ON c.customer_id = x.customer_id
			WHERE e.ticket_id = x.ticket_id AND e.body <> '' AND c.party_id = $1::uuid AND x.tenant_id = $2::uuid`,
		"ticket replies": `UPDATE customer.messages m SET facts = jsonb_set(m.facts, '{reply}', to_jsonb($3::text)), updated_at = NOW() FROM customer.customers c
			WHERE c.customer_id = m.customer_id AND m.facts ? 'reply' AND c.party_id = $1::uuid AND m.tenant_id = $2::uuid`,
	} {
		if _, err := db.Exec(ctx, query, h.PartyID, h.TenantID, ticket.Erased); err != nil {
			return fmt.Errorf("clear %s: %w", what, err)
		}
	}
	return nil
}

func (r *contactRepository) one(ctx context.Context, none error, query string, args ...any) error {
	tag, err := GetQueryer(ctx, r.pool).Exec(ctx, query, args...)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return none
	}
	return nil
}

// added turns the one-current-of-each-type index into ErrExists.
func added(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return contact.ErrExists
	}
	return err
}
