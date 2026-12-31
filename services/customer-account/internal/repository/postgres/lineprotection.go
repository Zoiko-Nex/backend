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
	"zoikonex/customer-account/internal/domain/lineprotection"
)

type lineProtectionRepository struct {
	pool *pgxpool.Pool
}

func NewLineProtectionRepository(pool *pgxpool.Pool) lineprotection.Repository {
	return &lineProtectionRepository{pool: pool}
}

const protectionColumns = `
	protection_id, tenant_id, brand_id, account_id, msisdn, COALESCE(pin_hash,''), pin_set_at,
	port_out_locked, port_lock_changed_at, COALESCE(port_lock_changed_by,''), COALESCE(port_lock_reason,''),
	sim_change_locked, sim_lock_changed_at, COALESCE(sim_lock_changed_by,''), COALESCE(sim_lock_reason,''),
	status, version, created_at, updated_at, COALESCE(created_by,''), COALESCE(updated_by,''),
	COALESCE(correlation_id,'')`

// lineProtectionColumns is protectionColumns qualified with the alias p, for
// the join in ActiveLine.
const lineProtectionColumns = `
	p.protection_id, p.tenant_id, p.brand_id, p.account_id, p.msisdn, COALESCE(p.pin_hash,''), p.pin_set_at,
	p.port_out_locked, p.port_lock_changed_at, COALESCE(p.port_lock_changed_by,''), COALESCE(p.port_lock_reason,''),
	p.sim_change_locked, p.sim_lock_changed_at, COALESCE(p.sim_lock_changed_by,''), COALESCE(p.sim_lock_reason,''),
	p.status, p.version, p.created_at, p.updated_at, COALESCE(p.created_by,''), COALESCE(p.updated_by,''),
	COALESCE(p.correlation_id,'')`

// protectionDest lists scan targets in protectionColumns order.
func protectionDest(p *lineprotection.Protection) []any {
	return []any{&p.ProtectionID, &p.TenantID, &p.BrandID, &p.AccountID, &p.MSISDN, &p.PINHash, &p.PINSetAt,
		&p.PortOutLocked, &p.PortLockChangedAt, &p.PortLockChangedBy, &p.PortLockReason,
		&p.SIMChangeLocked, &p.SIMLockChangedAt, &p.SIMLockChangedBy, &p.SIMLockReason,
		&p.Status, &p.Version, &p.CreatedAt, &p.UpdatedAt, &p.CreatedBy, &p.UpdatedBy, &p.CorrelationID}
}

func scanProtection(row pgx.Row) (*lineprotection.Protection, error) {
	var p lineprotection.Protection
	if err := row.Scan(protectionDest(&p)...); err != nil {
		return nil, err
	}
	return &p, nil
}

// openSeparation is safeconnections.Case.LocksAccount in SQL, for alias k.
const openSeparation = `k.status = 'COMPLETE' AND k.disposed_at IS NULL AND k.deleted_at IS NULL`

// accountLocked is true when an open separation request names the account, or
// a protected line on it. tenant and account are SQL expressions.
func accountLocked(tenant, account string) string {
	return `EXISTS (SELECT 1 FROM customer.safe_connections_cases k
		         WHERE k.tenant_id = ` + tenant + ` AND ` + openSeparation + `
		           AND (k.account_id = ` + account + ` OR EXISTS (
		                SELECT 1 FROM customer.safe_connections_case_lines kl
		                  JOIN customer.line_protections lp ON lp.tenant_id = kl.tenant_id AND lp.msisdn = kl.msisdn
		                       AND lp.status = 'ACTIVE' AND lp.deleted_at IS NULL
		                 WHERE kl.case_id = k.case_id AND kl.tenant_id = k.tenant_id AND kl.deleted_at IS NULL
		                   AND lp.account_id = ` + account + `)))`
}

func (r *lineProtectionRepository) AccountLocked(ctx context.Context, tenantID, accountID string) (bool, error) {
	return r.exists(ctx, "account lock", `SELECT `+accountLocked("$1::uuid", "$2::uuid"), tenantID, accountID)
}

func (r *lineProtectionRepository) AnyAccountLocked(ctx context.Context, tenantID string) (bool, error) {
	return r.exists(ctx, "open account locks",
		`SELECT EXISTS (SELECT 1 FROM customer.safe_connections_cases k WHERE k.tenant_id = $1::uuid AND `+openSeparation+`)`, tenantID)
}

func (r *lineProtectionRepository) exists(ctx context.Context, what, query string, args ...any) (bool, error) {
	var found bool
	if err := GetQueryer(ctx, r.pool).QueryRow(ctx, query, args...).Scan(&found); err != nil {
		return false, fmt.Errorf("%s: %w", what, err)
	}
	return found, nil
}

// ActiveLine reads the protection with its account's number and status and
// the account holder's postal code: the primary BILLING address first, then
// any primary address.
func (r *lineProtectionRepository) ActiveLine(ctx context.Context, tenantID, msisdn string) (*lineprotection.Line, error) {
	db := GetQueryer(ctx, r.pool)
	query := `SELECT ` + lineProtectionColumns + `,
		a.account_number, a.account_status,
		COALESCE((SELECT ad.postal_code
		            FROM customer.addresses ad
		           WHERE ad.party_id = c.party_id AND ad.deleted_at IS NULL AND ad.is_primary AND ad.status = 'ACTIVE'
		           ORDER BY (ad.address_type = 'BILLING') DESC, ad.updated_at DESC
		           LIMIT 1), ''),
		` + accountLocked("p.tenant_id", "p.account_id") + `,
		COALESCE(sep.sim_change, FALSE), COALESCE(sep.port_out, FALSE), COALESCE(sep.cancellation, FALSE)
		FROM customer.line_protections p
		JOIN customer.accounts  a ON a.account_id = p.account_id AND a.tenant_id = p.tenant_id
		JOIN customer.customers c ON c.customer_id = a.customer_id AND c.tenant_id = a.tenant_id
		LEFT JOIN LATERAL (
		    SELECT bool_or(kl.sim_change_requested) AS sim_change, bool_or(kl.port_out_requested) AS port_out,
		           bool_or(kl.cancellation_requested) AS cancellation
		      FROM customer.safe_connections_case_lines kl
		      JOIN customer.safe_connections_cases k ON k.case_id = kl.case_id AND k.tenant_id = kl.tenant_id
		     WHERE kl.tenant_id = p.tenant_id AND kl.msisdn = p.msisdn AND kl.deleted_at IS NULL
		       AND k.auth_status = 'VERIFIED' AND ` + openSeparation + `) sep ON TRUE
		WHERE p.tenant_id = $1::uuid AND p.msisdn = $2
		  AND p.status = 'ACTIVE' AND p.deleted_at IS NULL`
	var l lineprotection.Line
	dest := append(protectionDest(&l.Protection), &l.AccountNumber, &l.AccountStatus, &l.PostalCode,
		&l.Separation.AccountLocked, &l.Separation.SIMChangeRequested, &l.Separation.PortOutRequested,
		&l.Separation.CancellationRequested)
	err := db.QueryRow(ctx, query, tenantID, msisdn).Scan(dest...)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("line protection: %w", err)
	}
	return &l, nil
}

func (r *lineProtectionRepository) AlertEmailToken(ctx context.Context, tenantID, msisdn string) (string, error) {
	var token string
	err := GetQueryer(ctx, r.pool).QueryRow(ctx, `SELECT cm.pii_token::text
		FROM customer.line_protections p
		JOIN customer.accounts  a ON a.account_id = p.account_id AND a.tenant_id = p.tenant_id
		JOIN customer.customers c ON c.customer_id = a.customer_id AND c.tenant_id = a.tenant_id
		JOIN customer.contact_methods cm ON cm.party_id = c.party_id
		WHERE p.tenant_id = $1::uuid AND p.msisdn = $2
		  AND p.status = 'ACTIVE' AND p.deleted_at IS NULL AND c.erased_at IS NULL
		  AND cm.contact_type = 'EMAIL' AND cm.is_verified AND cm.pii_token IS NOT NULL
		  AND (cm.status = 'ACTIVE' OR (cm.status = 'REPLACED' AND cm.ended_at > NOW() - make_interval(secs => $3)))
		  AND NOT EXISTS (SELECT 1 FROM customer.line_alert_holds h
		      WHERE h.protection_id = p.protection_id AND h.status = 'ACTIVE' AND h.deleted_at IS NULL)
		ORDER BY cm.status = 'REPLACED' DESC, cm.ended_at
		LIMIT 1`, tenantID, msisdn, contact.EarlierContactPeriod.Seconds()).Scan(&token)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("line alert email: %w", err)
	}
	return token, nil
}

func (r *lineProtectionRepository) CountFailures(ctx context.Context, tenantID, msisdn string, since time.Time) (int, error) {
	db := GetQueryer(ctx, r.pool)
	var n int
	err := db.QueryRow(ctx, `SELECT COUNT(*) FROM customer.protection_requests
		WHERE tenant_id = $1::uuid AND msisdn = $2 AND request_type = 'PORT_OUT' AND created_at >= $3
		  AND reason = ANY($4) AND deleted_at IS NULL`,
		tenantID, msisdn, since, lineprotection.CredentialFailureReasons).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("port-out failures: %w", err)
	}
	return n, nil
}

func (r *lineProtectionRepository) RecordRequest(ctx context.Context, rec *lineprotection.RequestRecord) error {
	db := GetQueryer(ctx, r.pool)
	err := db.QueryRow(ctx, `INSERT INTO customer.protection_requests
		(tenant_id, brand_id, protection_id, request_type, msisdn, connector_id, answered_code, reason,
		 review_status, correlation_id, source_system, created_by)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6::uuid, $7, $8, $9, $10, 'integration-ecosystem', 'line-protection')
		RETURNING request_id, created_at`,
		rec.TenantID, nullStr(rec.BrandID), nullStr(rec.ProtectionID), rec.RequestType, rec.MSISDN,
		nullStr(rec.ConnectorID), rec.AnsweredCode, rec.Reason, rec.ReviewStatus, nullStr(rec.CorrelationID),
	).Scan(&rec.RequestID, &rec.CreatedAt)
	if err != nil {
		return fmt.Errorf("protection request record: %w", err)
	}
	return nil
}

const requestColumns = `
	request_id, request_type, tenant_id, COALESCE(brand_id::text,''), COALESCE(protection_id::text,''), msisdn,
	COALESCE(connector_id::text,''), answered_code, reason, review_status, resolved_at,
	COALESCE(resolved_by,''), COALESCE(resolution_note,''), created_at, COALESCE(correlation_id,''),
	confirmed_at, COALESCE(confirm_code,''), COALESCE(confirm_reason,'')`

func scanRequest(row pgx.Row) (*lineprotection.RequestRecord, error) {
	var v lineprotection.RequestRecord
	err := row.Scan(&v.RequestID, &v.RequestType, &v.TenantID, &v.BrandID, &v.ProtectionID, &v.MSISDN,
		&v.ConnectorID, &v.AnsweredCode, &v.Reason, &v.ReviewStatus, &v.ResolvedAt,
		&v.ResolvedBy, &v.ResolutionNote, &v.CreatedAt, &v.CorrelationID,
		&v.ConfirmedAt, &v.ConfirmCode, &v.ConfirmReason)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func (r *lineProtectionRepository) ListOpenRequests(ctx context.Context, tenantID string, limit int) ([]lineprotection.RequestRecord, error) {
	db := GetQueryer(ctx, r.pool)
	rows, err := db.Query(ctx, `SELECT `+requestColumns+`
		FROM customer.protection_requests
		WHERE tenant_id = $1::uuid AND review_status = 'OPEN' AND deleted_at IS NULL
		ORDER BY created_at
		LIMIT $2`, tenantID, limit)
	if err != nil {
		return nil, fmt.Errorf("open protection requests: %w", err)
	}
	defer rows.Close()
	out := []lineprotection.RequestRecord{}
	for rows.Next() {
		v, err := scanRequest(rows)
		if err != nil {
			return nil, fmt.Errorf("open protection requests scan: %w", err)
		}
		out = append(out, *v)
	}
	return out, rows.Err()
}

// GetRequest locks the row for the rest of the transaction (resolve and
// confirm change it); outside a transaction the lock ends with the statement.
func (r *lineProtectionRepository) GetRequest(ctx context.Context, tenantID, requestID string) (*lineprotection.RequestRecord, error) {
	db := GetQueryer(ctx, r.pool)
	v, err := scanRequest(db.QueryRow(ctx, `SELECT `+requestColumns+`
		FROM customer.protection_requests
		WHERE request_id = $1::uuid AND tenant_id = $2::uuid AND deleted_at IS NULL
		FOR UPDATE`, requestID, tenantID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("protection request get: %w", err)
	}
	return v, nil
}

// ResolveRequest closes an OPEN request. One already resolved is not touched
// (ErrNotOpen).
func (r *lineProtectionRepository) ResolveRequest(ctx context.Context, v *lineprotection.RequestRecord) error {
	db := GetQueryer(ctx, r.pool)
	tag, err := db.Exec(ctx, `UPDATE customer.protection_requests
		SET review_status = 'RESOLVED', resolved_at = $3, resolved_by = $4, resolution_note = $5,
		    updated_at = NOW(), updated_by = $4, version = version + 1
		WHERE request_id = $1::uuid AND tenant_id = $2::uuid AND review_status = 'OPEN'`,
		v.RequestID, v.TenantID, v.ResolvedAt, v.ResolvedBy, v.ResolutionNote)
	if err != nil {
		return fmt.Errorf("protection request resolve: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return lineprotection.ErrNotOpen
	}
	return nil
}

func (r *lineProtectionRepository) CreateProtection(ctx context.Context, p *lineprotection.Protection) error {
	db := GetQueryer(ctx, r.pool)
	err := db.QueryRow(ctx, `INSERT INTO customer.line_protections
		(tenant_id, brand_id, account_id, msisdn, pin_hash, pin_set_at, pin_set_by,
		 port_out_locked, port_lock_changed_at, port_lock_changed_by, port_lock_reason,
		 sim_change_locked, sim_lock_changed_at, sim_lock_changed_by, sim_lock_reason,
		 created_by, updated_by, correlation_id, source_system)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $15, $7, $8, $9, $10, $11, $12, $13, $14, $15, $15, $16, 'customer-account')
		RETURNING protection_id, status, version, created_at, updated_at`,
		p.TenantID, p.BrandID, p.AccountID, p.MSISDN, nullStr(p.PINHash), p.PINSetAt,
		p.PortOutLocked, p.PortLockChangedAt, nullStr(p.PortLockChangedBy), nullStr(p.PortLockReason),
		p.SIMChangeLocked, p.SIMLockChangedAt, nullStr(p.SIMLockChangedBy), nullStr(p.SIMLockReason),
		nullStr(p.CreatedBy), nullStr(p.CorrelationID),
	).Scan(&p.ProtectionID, &p.Status, &p.Version, &p.CreatedAt, &p.UpdatedAt)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return lineprotection.ErrLineTaken
	}
	if err != nil {
		return fmt.Errorf("line protection create: %w", err)
	}
	return nil
}

func (r *lineProtectionRepository) GetProtection(ctx context.Context, tenantID, protectionID string) (*lineprotection.Protection, error) {
	db := GetQueryer(ctx, r.pool)
	p, err := scanProtection(db.QueryRow(ctx, `SELECT `+protectionColumns+`
		FROM customer.line_protections
		WHERE protection_id = $1::uuid AND tenant_id = $2::uuid AND deleted_at IS NULL`, protectionID, tenantID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("line protection get: %w", err)
	}
	return p, nil
}

func (r *lineProtectionRepository) ListProtectionsByAccount(ctx context.Context, tenantID, accountID string) ([]lineprotection.Protection, error) {
	db := GetQueryer(ctx, r.pool)
	rows, err := db.Query(ctx, `SELECT `+protectionColumns+`
		FROM customer.line_protections
		WHERE tenant_id = $1::uuid AND account_id = $2::uuid AND deleted_at IS NULL
		ORDER BY created_at`, tenantID, accountID)
	if err != nil {
		return nil, fmt.Errorf("line protections list: %w", err)
	}
	defer rows.Close()
	out := []lineprotection.Protection{}
	for rows.Next() {
		p, err := scanProtection(rows)
		if err != nil {
			return nil, fmt.Errorf("line protections scan: %w", err)
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

func (r *lineProtectionRepository) UpdateProtection(ctx context.Context, p *lineprotection.Protection) error {
	db := GetQueryer(ctx, r.pool)
	err := db.QueryRow(ctx, `UPDATE customer.line_protections
		SET pin_hash = $4, pin_set_at = $5,
		    pin_set_by = CASE WHEN pin_set_at IS DISTINCT FROM $5 THEN $14 ELSE pin_set_by END,
		    port_out_locked = $6, port_lock_changed_at = $7, port_lock_changed_by = $8, port_lock_reason = $9,
		    sim_change_locked = $10, sim_lock_changed_at = $11, sim_lock_changed_by = $12, sim_lock_reason = $13,
		    updated_by = $14, updated_at = NOW(), version = version + 1
		WHERE protection_id = $1::uuid AND tenant_id = $2::uuid AND version = $3 AND deleted_at IS NULL
		RETURNING version, updated_at`,
		p.ProtectionID, p.TenantID, p.Version, nullStr(p.PINHash), p.PINSetAt,
		p.PortOutLocked, p.PortLockChangedAt, nullStr(p.PortLockChangedBy), nullStr(p.PortLockReason),
		p.SIMChangeLocked, p.SIMLockChangedAt, nullStr(p.SIMLockChangedBy), nullStr(p.SIMLockReason),
		nullStr(p.UpdatedBy),
	).Scan(&p.Version, &p.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return lineprotection.ErrVersionConflict
	}
	if err != nil {
		return fmt.Errorf("line protection update: %w", err)
	}
	return nil
}

func (r *lineProtectionRepository) MoveNumber(ctx context.Context, tenantID, customerID, oldMSISDN, msisdn, actor string) (*lineprotection.Protection, error) {
	p, err := scanProtection(GetQueryer(ctx, r.pool).QueryRow(ctx, `UPDATE customer.line_protections
		SET msisdn = $4, updated_by = $5, updated_at = NOW(), version = version + 1
		WHERE tenant_id = $1::uuid AND msisdn = $3 AND status = 'ACTIVE' AND deleted_at IS NULL
		  AND account_id IN (SELECT account_id FROM customer.accounts WHERE tenant_id = $1::uuid AND customer_id = $2::uuid)
		RETURNING `+protectionColumns, tenantID, customerID, oldMSISDN, msisdn, actor))
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return nil, nil
	case errors.As(err, &pgErr) && pgErr.Code == "23505":
		return nil, lineprotection.ErrLineTaken
	case err != nil:
		return nil, fmt.Errorf("line protection number: %w", err)
	}
	return p, nil
}

func (r *lineProtectionRepository) SummariseRequests(ctx context.Context, tenantID, requestType string, from, to time.Time) (*lineprotection.RequestSummary, error) {
	db := GetQueryer(ctx, r.pool)
	rows, err := db.Query(ctx, `SELECT request_id::text, answered_code, reason
		FROM customer.protection_requests
		WHERE tenant_id = $1::uuid AND request_type = $2 AND created_at >= $3 AND created_at < $4
		  AND deleted_at IS NULL
		ORDER BY created_at`, tenantID, requestType, from, to)
	if err != nil {
		return nil, fmt.Errorf("protection request summary: %w", err)
	}
	defer rows.Close()
	sum := &lineprotection.RequestSummary{RequestType: requestType, ByCode: map[string]int{},
		ByReason: map[string]int{}, RequestIDs: []string{}}
	for rows.Next() {
		var id, code, reason string
		if err := rows.Scan(&id, &code, &reason); err != nil {
			return nil, fmt.Errorf("protection request summary scan: %w", err)
		}
		sum.Received++
		sum.ByCode[code]++
		sum.ByReason[reason]++
		sum.RequestIDs = append(sum.RequestIDs, id)
	}
	return sum, rows.Err()
}

const measureColumns = `measure_id, tenant_id, COALESCE(brand_id::text,''), name, description, applies_to,
	deployed_at, retired_at, COALESCE(retirement_reason,''), status, version, created_at,
	COALESCE(created_by,''), COALESCE(updated_by,'')`

func scanMeasure(row pgx.Row) (*lineprotection.Measure, error) {
	var m lineprotection.Measure
	err := row.Scan(&m.MeasureID, &m.TenantID, &m.BrandID, &m.Name, &m.Description, &m.AppliesTo,
		&m.DeployedAt, &m.RetiredAt, &m.RetirementReason, &m.Status, &m.Version, &m.CreatedAt,
		&m.CreatedBy, &m.UpdatedBy)
	if err != nil {
		return nil, err
	}
	return &m, nil
}

func (r *lineProtectionRepository) CreateMeasure(ctx context.Context, m *lineprotection.Measure) error {
	db := GetQueryer(ctx, r.pool)
	err := db.QueryRow(ctx, `INSERT INTO customer.protection_measures
		(tenant_id, brand_id, name, description, applies_to, deployed_at, created_by, updated_by, correlation_id, source_system)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $7, $8, 'customer-account')
		RETURNING measure_id, status, version, created_at`,
		m.TenantID, nullStr(m.BrandID), m.Name, m.Description, m.AppliesTo, m.DeployedAt, nullStr(m.CreatedBy),
		nullStr(GetCorrelationID(ctx)),
	).Scan(&m.MeasureID, &m.Status, &m.Version, &m.CreatedAt)
	if err != nil {
		return fmt.Errorf("protection measure create: %w", err)
	}
	return nil
}

func (r *lineProtectionRepository) GetMeasure(ctx context.Context, tenantID, measureID string) (*lineprotection.Measure, error) {
	db := GetQueryer(ctx, r.pool)
	m, err := scanMeasure(db.QueryRow(ctx, `SELECT `+measureColumns+`
		FROM customer.protection_measures
		WHERE measure_id = $1::uuid AND tenant_id = $2::uuid AND deleted_at IS NULL`, measureID, tenantID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("protection measure get: %w", err)
	}
	return m, nil
}

func (r *lineProtectionRepository) ListMeasures(ctx context.Context, tenantID string, from, to time.Time) ([]lineprotection.Measure, error) {
	db := GetQueryer(ctx, r.pool)
	query := `SELECT ` + measureColumns + `
		FROM customer.protection_measures
		WHERE tenant_id = $1::uuid AND deleted_at IS NULL`
	args := []any{tenantID}
	if !from.IsZero() && !to.IsZero() {
		query += ` AND deployed_at < $3 AND (retired_at IS NULL OR retired_at >= $2)`
		args = append(args, from, to)
	}
	rows, err := db.Query(ctx, query+` ORDER BY deployed_at`, args...)
	if err != nil {
		return nil, fmt.Errorf("protection measures list: %w", err)
	}
	defer rows.Close()
	out := []lineprotection.Measure{}
	for rows.Next() {
		m, err := scanMeasure(rows)
		if err != nil {
			return nil, fmt.Errorf("protection measures scan: %w", err)
		}
		out = append(out, *m)
	}
	return out, rows.Err()
}

func (r *lineProtectionRepository) RetireMeasure(ctx context.Context, m *lineprotection.Measure) error {
	db := GetQueryer(ctx, r.pool)
	err := db.QueryRow(ctx, `UPDATE customer.protection_measures
		SET retired_at = $4, retirement_reason = $5, status = 'RETIRED', updated_by = $6,
		    updated_at = NOW(), version = version + 1
		WHERE measure_id = $1::uuid AND tenant_id = $2::uuid AND version = $3 AND retired_at IS NULL
		  AND deleted_at IS NULL
		RETURNING version`,
		m.MeasureID, m.TenantID, m.Version, m.RetiredAt, m.RetirementReason, nullStr(m.UpdatedBy),
	).Scan(&m.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		return lineprotection.ErrVersionConflict
	}
	if err != nil {
		return fmt.Errorf("protection measure retire: %w", err)
	}
	return nil
}

const alertHoldColumns = `hold_id::text, COALESCE(brand_id::text,''), protection_id::text, reason_code,
	COALESCE(case_ref,''), placed_at, placed_by, released_at, COALESCE(released_by,''), COALESCE(release_note,''),
	status, version`

func scanAlertHold(row pgx.Row) (*lineprotection.AlertHold, error) {
	var h lineprotection.AlertHold
	err := row.Scan(&h.HoldID, &h.BrandID, &h.ProtectionID, &h.ReasonCode, &h.CaseRef, &h.PlacedAt, &h.PlacedBy,
		&h.ReleasedAt, &h.ReleasedBy, &h.ReleaseNote, &h.Status, &h.Version)
	return &h, err
}

func (r *lineProtectionRepository) CreateAlertHold(ctx context.Context, h *lineprotection.AlertHold) error {
	err := GetQueryer(ctx, r.pool).QueryRow(ctx, `INSERT INTO customer.line_alert_holds
		(tenant_id, brand_id, protection_id, reason_code, case_ref, placed_at, placed_by, created_by, updated_by,
		 correlation_id, source_system)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $7, $7, $8, 'customer-account')
		RETURNING hold_id::text, status, version`,
		h.TenantID, nullStr(h.BrandID), h.ProtectionID, h.ReasonCode, nullStr(h.CaseRef), h.PlacedAt, h.PlacedBy,
		nullStr(GetCorrelationID(ctx)),
	).Scan(&h.HoldID, &h.Status, &h.Version)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return lineprotection.ErrHoldExists
	}
	if err != nil {
		return fmt.Errorf("line alert hold create: %w", err)
	}
	return nil
}

func (r *lineProtectionRepository) GetAlertHold(ctx context.Context, tenantID, holdID string) (*lineprotection.AlertHold, error) {
	h, err := scanAlertHold(GetQueryer(ctx, r.pool).QueryRow(ctx, `SELECT `+alertHoldColumns+`
		FROM customer.line_alert_holds
		WHERE hold_id = $1::uuid AND tenant_id = $2::uuid AND deleted_at IS NULL`, holdID, tenantID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("line alert hold get: %w", err)
	}
	h.TenantID = tenantID
	return h, nil
}

func (r *lineProtectionRepository) ListAlertHolds(ctx context.Context, tenantID, protectionID string) ([]lineprotection.AlertHold, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `SELECT `+alertHoldColumns+`
		FROM customer.line_alert_holds
		WHERE tenant_id = $1::uuid AND protection_id = $2::uuid AND deleted_at IS NULL
		ORDER BY placed_at DESC`, tenantID, protectionID)
	if err != nil {
		return nil, fmt.Errorf("line alert holds list: %w", err)
	}
	defer rows.Close()
	out := []lineprotection.AlertHold{}
	for rows.Next() {
		h, err := scanAlertHold(rows)
		if err != nil {
			return nil, fmt.Errorf("line alert holds scan: %w", err)
		}
		h.TenantID = tenantID
		out = append(out, *h)
	}
	return out, rows.Err()
}

func (r *lineProtectionRepository) ReleaseAlertHold(ctx context.Context, h *lineprotection.AlertHold) error {
	err := GetQueryer(ctx, r.pool).QueryRow(ctx, `UPDATE customer.line_alert_holds
		SET released_at = $4, released_by = $5, release_note = $6, status = 'RELEASED', updated_by = $5,
		    updated_at = NOW(), version = version + 1
		WHERE hold_id = $1::uuid AND tenant_id = $2::uuid AND version = $3 AND status = 'ACTIVE'
		  AND deleted_at IS NULL
		RETURNING version`,
		h.HoldID, h.TenantID, h.Version, h.ReleasedAt, h.ReleasedBy, h.ReleaseNote,
	).Scan(&h.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		return lineprotection.ErrVersionConflict
	}
	if err != nil {
		return fmt.Errorf("line alert hold release: %w", err)
	}
	return nil
}

// AlertWithheld looks at every protection row for the number, whatever its
// status: a hold must keep working while a line is being separated or moved.
func (r *lineProtectionRepository) AlertWithheld(ctx context.Context, tenantID, msisdn string) (bool, error) {
	var held bool
	err := GetQueryer(ctx, r.pool).QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM customer.line_alert_holds h
		JOIN customer.line_protections p ON p.protection_id = h.protection_id AND p.tenant_id = h.tenant_id
		WHERE h.tenant_id = $1::uuid AND p.msisdn = $2 AND h.status = 'ACTIVE' AND h.deleted_at IS NULL)`,
		tenantID, msisdn).Scan(&held)
	if err != nil {
		return false, fmt.Errorf("line alert hold check: %w", err)
	}
	return held, nil
}

// evidenceTargets maps an aggregate type to its table and id column. Only
// these are written; any other type is refused.
var evidenceTargets = map[string][2]string{
	"LineAlertHold":     {"customer.line_alert_holds", "hold_id"},
	"ProtectionRequest": {"customer.protection_requests", "request_id"},
	"LineProtection":    {"customer.line_protections", "protection_id"},
	"ProtectionMeasure": {"customer.protection_measures", "measure_id"},
}

func (r *lineProtectionRepository) SetEvidenceID(ctx context.Context, aggregateType, tenantID, aggregateID, evidenceID string) error {
	t, ok := evidenceTargets[aggregateType]
	if !ok {
		return fmt.Errorf("evidence id: unknown aggregate type %q", aggregateType)
	}
	db := GetQueryer(ctx, r.pool)
	tag, err := db.Exec(ctx, `UPDATE `+t[0]+` SET evidence_id = $3 WHERE `+t[1]+` = $1::uuid AND tenant_id = $2::uuid`,
		aggregateID, tenantID, evidenceID)
	if err != nil {
		return fmt.Errorf("evidence id: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("evidence id: %s %s not found", aggregateType, aggregateID)
	}
	return nil
}

func (r *lineProtectionRepository) RecordConfirmation(ctx context.Context, v *lineprotection.RequestRecord) error {
	db := GetQueryer(ctx, r.pool)
	tag, err := db.Exec(ctx, `UPDATE customer.protection_requests
		SET confirmed_at = $3, confirm_code = $4, confirm_reason = $5,
		    updated_at = NOW(), updated_by = 'line-protection', version = version + 1
		WHERE request_id = $1::uuid AND tenant_id = $2::uuid AND request_type = 'SIM_CHANGE'
		  AND answered_code = 'ALLOWED' AND deleted_at IS NULL`,
		v.RequestID, v.TenantID, v.ConfirmedAt, v.ConfirmCode, v.ConfirmReason)
	if err != nil {
		return fmt.Errorf("SIM-change confirmation: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return lineprotection.ErrNotConfirmable
	}
	return nil
}
