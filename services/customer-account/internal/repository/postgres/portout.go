package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/customer-account/internal/domain/portout"
)

type portOutRepository struct {
	pool *pgxpool.Pool
}

func NewPortOutRepository(pool *pgxpool.Pool) portout.Repository {
	return &portOutRepository{pool: pool}
}

const protectionColumns = `
	protection_id, tenant_id, brand_id, account_id, msisdn, COALESCE(pin_hash,''), pin_set_at,
	port_out_locked, lock_changed_at, COALESCE(lock_changed_by,''), COALESCE(lock_reason,''),
	status, version, created_at, updated_at, COALESCE(created_by,''), COALESCE(updated_by,''),
	COALESCE(correlation_id,'')`

// lineProtectionColumns is protectionColumns qualified with the alias p, for
// the join in LineForValidation.
const lineProtectionColumns = `
	p.protection_id, p.tenant_id, p.brand_id, p.account_id, p.msisdn, COALESCE(p.pin_hash,''), p.pin_set_at,
	p.port_out_locked, p.lock_changed_at, COALESCE(p.lock_changed_by,''), COALESCE(p.lock_reason,''),
	p.status, p.version, p.created_at, p.updated_at, COALESCE(p.created_by,''), COALESCE(p.updated_by,''),
	COALESCE(p.correlation_id,'')`

func scanProtection(row pgx.Row) (*portout.Protection, error) {
	var p portout.Protection
	if err := row.Scan(protectionDest(&p)...); err != nil {
		return nil, err
	}
	return &p, nil
}

// protectionDest lists scan targets in protectionColumns order.
func protectionDest(p *portout.Protection) []any {
	return []any{&p.ProtectionID, &p.TenantID, &p.BrandID, &p.AccountID, &p.MSISDN, &p.PINHash, &p.PINSetAt,
		&p.Locked, &p.LockChangedAt, &p.LockChangedBy, &p.LockReason,
		&p.Status, &p.Version, &p.CreatedAt, &p.UpdatedAt, &p.CreatedBy, &p.UpdatedBy, &p.CorrelationID}
}

// LineForValidation reads the protection with its account's number and status
// and the account holder's postal code: the primary BILLING address first, then
// any primary address.
func (r *portOutRepository) LineForValidation(ctx context.Context, tenantID, msisdn string) (*portout.Line, error) {
	db := GetQueryer(ctx, r.pool)
	query := `SELECT ` + lineProtectionColumns + `,
		a.account_number, a.account_status,
		COALESCE((SELECT ad.postal_code
		            FROM customer.addresses ad
		           WHERE ad.party_id = c.party_id AND ad.deleted_at IS NULL AND ad.is_primary
		           ORDER BY (ad.address_type = 'BILLING') DESC, ad.updated_at DESC
		           LIMIT 1), '')
		FROM customer.port_out_protections p
		JOIN customer.accounts  a ON a.account_id = p.account_id AND a.tenant_id = p.tenant_id
		JOIN customer.customers c ON c.customer_id = a.customer_id AND c.tenant_id = a.tenant_id
		WHERE p.tenant_id = $1::uuid AND p.msisdn = $2
		  AND p.status = 'ACTIVE' AND p.deleted_at IS NULL`
	var l portout.Line
	dest := append(protectionDest(&l.Protection), &l.AccountNumber, &l.AccountStatus, &l.PostalCode)
	err := db.QueryRow(ctx, query, tenantID, msisdn).Scan(dest...)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("port-out line: %w", err)
	}
	return &l, nil
}

func (r *portOutRepository) CountFailures(ctx context.Context, tenantID, msisdn string, since time.Time) (int, error) {
	db := GetQueryer(ctx, r.pool)
	var n int
	err := db.QueryRow(ctx, `SELECT COUNT(*) FROM customer.port_out_validations
		WHERE tenant_id = $1::uuid AND msisdn = $2 AND created_at >= $3
		  AND reason = ANY($4) AND deleted_at IS NULL`,
		tenantID, msisdn, since, portout.CredentialFailureReasons).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("port-out failures: %w", err)
	}
	return n, nil
}

func (r *portOutRepository) RecordValidation(ctx context.Context, v *portout.Validation) error {
	db := GetQueryer(ctx, r.pool)
	err := db.QueryRow(ctx, `INSERT INTO customer.port_out_validations
		(tenant_id, brand_id, protection_id, msisdn, connector_id, answered_code, reason, review_status,
		 correlation_id, source_system, created_by)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5::uuid, $6, $7, $8, $9, 'integration-ecosystem', 'port-out-validator')
		RETURNING validation_id, created_at`,
		v.TenantID, nullStr(v.BrandID), nullStr(v.ProtectionID), v.MSISDN, nullStr(v.ConnectorID),
		v.AnsweredCode, v.Reason, v.ReviewStatus, nullStr(v.CorrelationID),
	).Scan(&v.ValidationID, &v.CreatedAt)
	if err != nil {
		return fmt.Errorf("port-out validation record: %w", err)
	}
	return nil
}

const validationColumns = `
	validation_id, tenant_id, COALESCE(brand_id::text,''), COALESCE(protection_id::text,''), msisdn,
	COALESCE(connector_id::text,''), answered_code, reason, review_status, resolved_at,
	COALESCE(resolved_by,''), COALESCE(resolution_note,''), created_at, COALESCE(correlation_id,'')`

func scanValidation(row pgx.Row) (*portout.Validation, error) {
	var v portout.Validation
	err := row.Scan(&v.ValidationID, &v.TenantID, &v.BrandID, &v.ProtectionID, &v.MSISDN,
		&v.ConnectorID, &v.AnsweredCode, &v.Reason, &v.ReviewStatus, &v.ResolvedAt,
		&v.ResolvedBy, &v.ResolutionNote, &v.CreatedAt, &v.CorrelationID)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func (r *portOutRepository) ListOpenValidations(ctx context.Context, tenantID string, limit int) ([]portout.Validation, error) {
	db := GetQueryer(ctx, r.pool)
	rows, err := db.Query(ctx, `SELECT `+validationColumns+`
		FROM customer.port_out_validations
		WHERE tenant_id = $1::uuid AND review_status = 'OPEN' AND deleted_at IS NULL
		ORDER BY created_at
		LIMIT $2`, tenantID, limit)
	if err != nil {
		return nil, fmt.Errorf("port-out open validations: %w", err)
	}
	defer rows.Close()
	out := []portout.Validation{}
	for rows.Next() {
		v, err := scanValidation(rows)
		if err != nil {
			return nil, fmt.Errorf("port-out open validations scan: %w", err)
		}
		out = append(out, *v)
	}
	return out, rows.Err()
}

func (r *portOutRepository) GetValidation(ctx context.Context, tenantID, validationID string) (*portout.Validation, error) {
	db := GetQueryer(ctx, r.pool)
	v, err := scanValidation(db.QueryRow(ctx, `SELECT `+validationColumns+`
		FROM customer.port_out_validations
		WHERE validation_id = $1::uuid AND tenant_id = $2::uuid AND deleted_at IS NULL`, validationID, tenantID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("port-out validation get: %w", err)
	}
	return v, nil
}

// ResolveValidation closes an OPEN validation. A validation already resolved
// is not touched (ErrNotOpen).
func (r *portOutRepository) ResolveValidation(ctx context.Context, v *portout.Validation) error {
	db := GetQueryer(ctx, r.pool)
	tag, err := db.Exec(ctx, `UPDATE customer.port_out_validations
		SET review_status = 'RESOLVED', resolved_at = $3, resolved_by = $4, resolution_note = $5,
		    updated_at = NOW(), updated_by = $4, version = version + 1
		WHERE validation_id = $1::uuid AND tenant_id = $2::uuid AND review_status = 'OPEN'`,
		v.ValidationID, v.TenantID, v.ResolvedAt, v.ResolvedBy, v.ResolutionNote)
	if err != nil {
		return fmt.Errorf("port-out validation resolve: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return portout.ErrNotOpen
	}
	return nil
}

func (r *portOutRepository) CreateProtection(ctx context.Context, p *portout.Protection) error {
	db := GetQueryer(ctx, r.pool)
	err := db.QueryRow(ctx, `INSERT INTO customer.port_out_protections
		(tenant_id, brand_id, account_id, msisdn, pin_hash, pin_set_at, port_out_locked,
		 lock_changed_at, lock_changed_by, lock_reason, created_by, updated_by, correlation_id, source_system)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8, $9, $10, $11, $11, $12, 'customer-account')
		RETURNING protection_id, status, version, created_at, updated_at`,
		p.TenantID, p.BrandID, p.AccountID, p.MSISDN, nullStr(p.PINHash), p.PINSetAt, p.Locked,
		p.LockChangedAt, nullStr(p.LockChangedBy), nullStr(p.LockReason), nullStr(p.CreatedBy), nullStr(p.CorrelationID),
	).Scan(&p.ProtectionID, &p.Status, &p.Version, &p.CreatedAt, &p.UpdatedAt)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return portout.ErrLineTaken
	}
	if err != nil {
		return fmt.Errorf("port-out protection create: %w", err)
	}
	return nil
}

func (r *portOutRepository) GetProtection(ctx context.Context, tenantID, protectionID string) (*portout.Protection, error) {
	db := GetQueryer(ctx, r.pool)
	p, err := scanProtection(db.QueryRow(ctx, `SELECT `+protectionColumns+`
		FROM customer.port_out_protections
		WHERE protection_id = $1::uuid AND tenant_id = $2::uuid AND deleted_at IS NULL`, protectionID, tenantID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("port-out protection get: %w", err)
	}
	return p, nil
}

func (r *portOutRepository) ListProtectionsByAccount(ctx context.Context, tenantID, accountID string) ([]portout.Protection, error) {
	db := GetQueryer(ctx, r.pool)
	rows, err := db.Query(ctx, `SELECT `+protectionColumns+`
		FROM customer.port_out_protections
		WHERE tenant_id = $1::uuid AND account_id = $2::uuid AND deleted_at IS NULL
		ORDER BY created_at`, tenantID, accountID)
	if err != nil {
		return nil, fmt.Errorf("port-out protections list: %w", err)
	}
	defer rows.Close()
	out := []portout.Protection{}
	for rows.Next() {
		p, err := scanProtection(rows)
		if err != nil {
			return nil, fmt.Errorf("port-out protections scan: %w", err)
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

func (r *portOutRepository) UpdateProtection(ctx context.Context, p *portout.Protection) error {
	db := GetQueryer(ctx, r.pool)
	err := db.QueryRow(ctx, `UPDATE customer.port_out_protections
		SET pin_hash = $4, pin_set_at = $5, port_out_locked = $6, lock_changed_at = $7,
		    lock_changed_by = $8, lock_reason = $9, updated_by = $10, updated_at = NOW(),
		    version = version + 1
		WHERE protection_id = $1::uuid AND tenant_id = $2::uuid AND version = $3 AND deleted_at IS NULL
		RETURNING version, updated_at`,
		p.ProtectionID, p.TenantID, p.Version, nullStr(p.PINHash), p.PINSetAt, p.Locked, p.LockChangedAt,
		nullStr(p.LockChangedBy), nullStr(p.LockReason), nullStr(p.UpdatedBy),
	).Scan(&p.Version, &p.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return portout.ErrVersionConflict
	}
	if err != nil {
		return fmt.Errorf("port-out protection update: %w", err)
	}
	return nil
}
