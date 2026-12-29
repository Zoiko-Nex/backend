package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/customer-account/internal/domain/record"
)

type recordRepository struct{ pool *pgxpool.Pool }

// NewRecordRepository keeps the identity checks of the customer page (migration 000016).
func NewRecordRepository(pool *pgxpool.Pool) record.Repository { return &recordRepository{pool: pool} }

func (r *recordRepository) Latest(ctx context.Context, tenantID, customerID, staff string) (*record.Check, error) {
	c := record.Check{TenantID: tenantID, CustomerID: customerID, Staff: staff}
	err := GetQueryer(ctx, r.pool).QueryRow(ctx, `SELECT check_id::text, brand_id::text, method, status, reason, COALESCE(code_hash, ''),
			code_expires_at, wrong_tries, open_until, COALESCE(evidence_id, ''), created_at
		FROM customer.identity_checks WHERE tenant_id = $1::uuid AND customer_id = $2::uuid AND staff = $3
		ORDER BY created_at DESC LIMIT 1`, tenantID, customerID, staff).
		Scan(&c.ID, &c.BrandID, &c.Method, &c.Status, &c.Reason, &c.CodeHash, &c.CodeExpires, &c.WrongTries, &c.OpenUntil, &c.EvidenceID, &c.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("identity check: %w", err)
	}
	return &c, nil
}

func (r *recordRepository) WrongSince(ctx context.Context, tenantID, customerID string, from time.Time) (n int, err error) {
	err = GetQueryer(ctx, r.pool).QueryRow(ctx, `SELECT COALESCE(SUM(wrong_tries), 0) FROM customer.identity_checks
		WHERE tenant_id = $1::uuid AND customer_id = $2::uuid AND updated_at > $3`, tenantID, customerID, from).Scan(&n)
	return n, err
}

func (r *recordRepository) Add(ctx context.Context, c *record.Check) error {
	_, err := GetQueryer(ctx, r.pool).Exec(ctx, `INSERT INTO customer.identity_checks (check_id, tenant_id, brand_id, customer_id, staff, method,
			status, reason, code_hash, code_expires_at, wrong_tries, open_until, evidence_id, correlation_id, created_at, updated_at)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $15)`,
		c.ID, c.TenantID, c.BrandID, c.CustomerID, c.Staff, c.Method, c.Status, c.Reason, nullStr(c.CodeHash), c.CodeExpires, c.WrongTries,
		c.OpenUntil, nullStr(c.EvidenceID), nullStr(GetCorrelationID(ctx)), c.CreatedAt)
	return err
}

func (r *recordRepository) Save(ctx context.Context, c *record.Check) error {
	_, err := GetQueryer(ctx, r.pool).Exec(ctx, `UPDATE customer.identity_checks SET status = $3, wrong_tries = $4, open_until = $5,
			evidence_id = $6, code_hash = $7, updated_at = NOW()
		WHERE tenant_id = $1::uuid AND check_id = $2::uuid`, c.TenantID, c.ID, c.Status, c.WrongTries, c.OpenUntil, nullStr(c.EvidenceID), nullStr(c.CodeHash))
	return err
}

func (r *recordRepository) texts(ctx context.Context, what, query string, args ...any) ([]string, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (r *recordRepository) PINs(ctx context.Context, tenantID, customerID, staff string, since time.Time) ([]string, error) {
	return r.texts(ctx, "line PINs", `SELECT l.pin_hash FROM customer.line_protections l
		JOIN customer.accounts a ON a.account_id = l.account_id AND a.tenant_id = l.tenant_id
		WHERE l.tenant_id = $1::uuid AND a.customer_id = $2::uuid AND l.status = 'ACTIVE' AND l.deleted_at IS NULL AND COALESCE(l.pin_hash, '') <> ''
		  AND NOT (COALESCE(l.pin_set_by, '') = $3 AND COALESCE(l.pin_set_at, NOW()) > $4)
		LIMIT 20`, tenantID, customerID, staff, since)
}

func (r *recordRepository) NameToken(ctx context.Context, tenantID, customerID string) (token string, err error) {
	err = GetQueryer(ctx, r.pool).QueryRow(ctx, `SELECT p.pii_token::text FROM customer.customers c
		JOIN customer.parties p ON p.party_id = c.party_id AND p.tenant_id = c.tenant_id
		WHERE c.tenant_id = $1::uuid AND c.customer_id = $2::uuid`, tenantID, customerID).Scan(&token)
	return token, err
}

func (r *recordRepository) Accounts(ctx context.Context, tenantID, customerID string) ([]string, error) {
	return r.texts(ctx, "accounts", `SELECT account_id::text FROM customer.accounts
		WHERE tenant_id = $1::uuid AND customer_id = $2::uuid AND deleted_at IS NULL ORDER BY created_at DESC`, tenantID, customerID)
}

func (r *recordRepository) Requests(ctx context.Context, tenantID, customerID string) ([]record.Request, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `SELECT q.request_id::text, q.request_type, q.msisdn, q.answered_code, q.review_status, q.created_at
		FROM customer.protection_requests q
		JOIN customer.line_protections l ON l.protection_id = q.protection_id AND l.tenant_id = q.tenant_id
		JOIN customer.accounts a ON a.account_id = l.account_id AND a.tenant_id = l.tenant_id
		WHERE q.tenant_id = $1::uuid AND a.customer_id = $2::uuid AND q.deleted_at IS NULL
		  AND NOT EXISTS (SELECT 1 FROM customer.line_alert_holds h WHERE h.tenant_id = q.tenant_id AND h.protection_id = q.protection_id AND h.deleted_at IS NULL)
		ORDER BY q.created_at DESC LIMIT $3`, tenantID, customerID, record.Shown)
	if err != nil {
		return nil, fmt.Errorf("line requests: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (q record.Request, err error) {
		err = row.Scan(&q.ID, &q.Kind, &q.MSISDN, &q.Answer, &q.ReviewStatus, &q.CreatedAt)
		return q, err
	})
}

func (r *recordRepository) Messages(ctx context.Context, tenantID, customerID string) ([]record.Message, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `SELECT message_id::text, kind, channel, status, created_at FROM customer.messages
		WHERE tenant_id = $1::uuid AND customer_id = $2::uuid ORDER BY created_at DESC LIMIT $3`, tenantID, customerID, record.Shown)
	if err != nil {
		return nil, fmt.Errorf("messages: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (m record.Message, err error) {
		err = row.Scan(&m.ID, &m.Kind, &m.Channel, &m.Status, &m.CreatedAt)
		return m, err
	})
}

func (r *recordRepository) LogView(ctx context.Context, c *record.Check) error {
	_, err := GetQueryer(ctx, r.pool).Exec(ctx, `INSERT INTO customer.record_views (tenant_id, customer_id, check_id, staff, correlation_id)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5)`, c.TenantID, c.CustomerID, c.ID, c.Staff, nullStr(GetCorrelationID(ctx)))
	return err
}
