package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	sc "zoikonex/customer-account/internal/domain/safeconnections"
)

// SafeConnectionsRepository stores line separation cases (migration 000009).
// Restricted data: no raw personal data is ever written here (ZN-ADR-013).
type SafeConnectionsRepository struct{ pool *pgxpool.Pool }

func NewSafeConnectionsRepository(pool *pgxpool.Pool) *SafeConnectionsRepository {
	return &SafeConnectionsRepository{pool: pool}
}

var _ sc.Repository = (*SafeConnectionsRepository)(nil)

const scCaseColumns = `case_id::text, COALESCE(account_id::text,''), status,
	COALESCE(relief_requested,FALSE), COALESCE(names_provided,FALSE), COALESCE(contact_method,''),
	COALESCE(contact_language,''), COALESCE(represented,FALSE), COALESCE(representative_info_provided,FALSE),
	COALESCE(in_care_affidavit,FALSE), COALESCE(evidence_type,''), auth_status, COALESCE(auth_method,''),
	received_at, completed_at, due_at, submission_notice_at, outcome_notice_at, formal_notice_date_at,
	closed_at, COALESCE(close_reason,''), alternatives_offered, dispose_after, disposed_at,
	retain_until, COALESCE(retention_ref,''), handled_by, version`

func scanCase(row pgx.Row) (*sc.Case, error) {
	var c sc.Case
	k := &c.Checklist
	err := row.Scan(&c.CaseID, &c.AccountID, &c.Status, &k.ReliefRequested, &k.NamesProvided, &k.ContactMethod,
		&k.ContactLanguage, &k.Represented, &k.RepresentativeInfoProvided, &k.InCareAffidavit, &k.EvidenceType,
		&c.AuthStatus, &c.AuthMethod, &c.ReceivedAt, &c.CompletedAt, &c.DueAt, &c.SubmissionNoticeAt,
		&c.OutcomeNoticeAt, &c.FormalNoticeDateAt, &c.ClosedAt, &c.CloseReason, &c.AlternativesOffered,
		&c.DisposeAfter, &c.DisposedAt, &c.RetainUntil, &c.RetentionRef, &c.HandledBy, &c.Version)
	return &c, err
}

func (r *SafeConnectionsRepository) Create(ctx context.Context, c *sc.Case) error {
	db := GetQueryer(ctx, r.pool)
	k := c.Checklist
	err := db.QueryRow(ctx, `INSERT INTO customer.safe_connections_cases
		(tenant_id, account_id, status, relief_requested, names_provided, contact_method, contact_language,
		 represented, representative_info_provided, in_care_affidavit, evidence_type, auth_status, auth_method,
		 received_at, completed_at, due_at, dispose_after, handled_by, created_by, updated_by, correlation_id, source_system)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $18, $18, $19, 'customer-account')
		RETURNING case_id::text, version`,
		c.TenantID, nullStr(c.AccountID), c.Status, k.ReliefRequested, k.NamesProvided, nullStr(k.ContactMethod),
		nullStr(k.ContactLanguage), k.Represented, k.RepresentativeInfoProvided, k.InCareAffidavit, nullStr(k.EvidenceType),
		c.AuthStatus, nullStr(c.AuthMethod), c.ReceivedAt, c.CompletedAt, c.DueAt, c.DisposeAfter, c.HandledBy,
		nullStr(GetCorrelationID(ctx)),
	).Scan(&c.CaseID, &c.Version)
	if err != nil {
		return fmt.Errorf("safe connections case create: %w", err)
	}
	for _, l := range c.Lines {
		if _, err := db.Exec(ctx, `INSERT INTO customer.safe_connections_case_lines
			(case_id, tenant_id, msisdn, role, protection_id, sim_change_requested, port_out_requested, cancellation_requested, created_by, updated_by, source_system)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5::uuid, $6, $7, $8, $9, $9, 'customer-account')`,
			c.CaseID, c.TenantID, l.MSISDN, l.Role, nullStr(l.ProtectionID), l.SIMChangeRequested, l.PortOutRequested,
			l.CancellationRequested, c.HandledBy); err != nil {
			return fmt.Errorf("safe connections case line: %w", err)
		}
	}
	return nil
}

func (r *SafeConnectionsRepository) Get(ctx context.Context, tenantID, caseID string) (*sc.Case, error) {
	c, err := scanCase(GetQueryer(ctx, r.pool).QueryRow(ctx, `SELECT `+scCaseColumns+`
		FROM customer.safe_connections_cases
		WHERE case_id = $1::uuid AND tenant_id = $2::uuid AND deleted_at IS NULL`, caseID, tenantID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("safe connections case get: %w", err)
	}
	c.TenantID = tenantID
	if err := r.loadLines(ctx, tenantID, []*sc.Case{c}); err != nil {
		return nil, err
	}
	return c, nil
}

func (r *SafeConnectionsRepository) ListOpen(ctx context.Context, tenantID string, limit int) ([]sc.Case, error) {
	return r.list(ctx, `closed_at IS NULL AND deleted_at IS NULL ORDER BY due_at`, tenantID, limit)
}

func (r *SafeConnectionsRepository) ListClosed(ctx context.Context, tenantID string, limit int) ([]sc.Case, error) {
	return r.list(ctx, `closed_at IS NOT NULL AND disposed_at IS NULL AND deleted_at IS NULL ORDER BY closed_at DESC`, tenantID, limit)
}

// list reads a tenant's cases; which is the rest of the WHERE and the ORDER BY.
func (r *SafeConnectionsRepository) list(ctx context.Context, which, tenantID string, limit int) ([]sc.Case, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `SELECT `+scCaseColumns+`
		FROM customer.safe_connections_cases
		WHERE tenant_id = $1::uuid AND `+which+` LIMIT $2`, tenantID, limit)
	if err != nil {
		return nil, fmt.Errorf("safe connections cases list: %w", err)
	}
	defer rows.Close()
	ptrs := []*sc.Case{}
	for rows.Next() {
		c, err := scanCase(rows)
		if err != nil {
			return nil, fmt.Errorf("safe connections cases scan: %w", err)
		}
		c.TenantID = tenantID
		ptrs = append(ptrs, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := r.loadLines(ctx, tenantID, ptrs); err != nil {
		return nil, err
	}
	out := make([]sc.Case, len(ptrs))
	for i, c := range ptrs {
		out[i] = *c
	}
	return out, nil
}

func (r *SafeConnectionsRepository) loadLines(ctx context.Context, tenantID string, cases []*sc.Case) error {
	if len(cases) == 0 {
		return nil
	}
	ids, byID := make([]string, len(cases)), map[string]*sc.Case{}
	for i, c := range cases {
		ids[i], byID[c.CaseID], c.Lines = c.CaseID, c, []sc.Line{}
	}
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `SELECT case_id::text, msisdn, role, COALESCE(protection_id::text,''),
			sim_change_requested, port_out_requested, cancellation_requested
		FROM customer.safe_connections_case_lines
		WHERE tenant_id = $1::uuid AND case_id = ANY($2::uuid[]) AND deleted_at IS NULL
		ORDER BY case_id, created_at, msisdn`, tenantID, ids)
	if err != nil {
		return fmt.Errorf("safe connections case lines: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var l sc.Line
		if err := rows.Scan(&id, &l.MSISDN, &l.Role, &l.ProtectionID, &l.SIMChangeRequested, &l.PortOutRequested, &l.CancellationRequested); err != nil {
			return fmt.Errorf("safe connections case lines scan: %w", err)
		}
		byID[id].Lines = append(byID[id].Lines, l)
	}
	return rows.Err()
}

func (r *SafeConnectionsRepository) Update(ctx context.Context, c *sc.Case) error {
	k := c.Checklist
	err := GetQueryer(ctx, r.pool).QueryRow(ctx, `UPDATE customer.safe_connections_cases
		SET status = $4, relief_requested = $5, names_provided = $6, contact_method = $7, contact_language = $8,
		    represented = $9, representative_info_provided = $10, in_care_affidavit = $11, evidence_type = $12,
		    auth_status = $13, auth_method = $14, completed_at = $15, due_at = $16,
		    submission_notice_at = $17, outcome_notice_at = $18, formal_notice_date_at = $19,
		    closed_at = $20, close_reason = $21, alternatives_offered = $22, handled_by = $23,
		    retain_until = $24, retention_ref = $25, updated_by = $23, updated_at = NOW(), version = version + 1
		WHERE case_id = $1::uuid AND tenant_id = $2::uuid AND version = $3 AND disposed_at IS NULL AND deleted_at IS NULL
		RETURNING version`,
		c.CaseID, c.TenantID, c.Version, c.Status, k.ReliefRequested, k.NamesProvided, nullStr(k.ContactMethod),
		nullStr(k.ContactLanguage), k.Represented, k.RepresentativeInfoProvided, k.InCareAffidavit, nullStr(k.EvidenceType),
		c.AuthStatus, nullStr(c.AuthMethod), c.CompletedAt, c.DueAt, c.SubmissionNoticeAt, c.OutcomeNoticeAt,
		c.FormalNoticeDateAt, c.ClosedAt, nullStr(c.CloseReason), c.AlternativesOffered, c.HandledBy,
		c.RetainUntil, nullStr(c.RetentionRef),
	).Scan(&c.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		return sc.ErrVersionConflict
	}
	if err != nil {
		return fmt.Errorf("safe connections case update: %w", err)
	}
	for _, l := range c.Lines {
		if _, err := GetQueryer(ctx, r.pool).Exec(ctx, `UPDATE customer.safe_connections_case_lines
			SET sim_change_requested = $4, port_out_requested = $5, cancellation_requested = $6, updated_by = $7, updated_at = NOW(), version = version + 1
			WHERE case_id = $1::uuid AND tenant_id = $2::uuid AND msisdn = $3
			  AND (sim_change_requested, port_out_requested, cancellation_requested)
			      IS DISTINCT FROM ($4::boolean, $5::boolean, $6::boolean)`,
			c.CaseID, c.TenantID, l.MSISDN, l.SIMChangeRequested, l.PortOutRequested, l.CancellationRequested, c.HandledBy); err != nil {
			return fmt.Errorf("safe connections case line update: %w", err)
		}
	}
	return nil
}

// ListAtRisk reads across tenants: it feeds the operator's deadline alert, which
// names only the tenant and the case.
func (r *SafeConnectionsRepository) ListAtRisk(ctx context.Context, before time.Time, limit int) ([]sc.Case, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `SELECT case_id::text, tenant_id::text, status, due_at
		FROM customer.safe_connections_cases
		WHERE closed_at IS NULL AND disposed_at IS NULL AND deleted_at IS NULL AND due_at < $1
		ORDER BY due_at LIMIT $2`, before, limit)
	if err != nil {
		return nil, fmt.Errorf("safe connections cases at risk: %w", err)
	}
	defer rows.Close()
	out := []sc.Case{}
	for rows.Next() {
		var c sc.Case
		if err := rows.Scan(&c.CaseID, &c.TenantID, &c.Status, &c.DueAt); err != nil {
			return nil, fmt.Errorf("safe connections cases at risk scan: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (r *SafeConnectionsRepository) DisposeDue(ctx context.Context, now time.Time, limit int) ([]sc.Case, error) {
	db := GetQueryer(ctx, r.pool)
	rows, err := db.Query(ctx, `UPDATE customer.safe_connections_cases
		SET relief_requested = NULL, names_provided = NULL, contact_method = NULL, contact_language = NULL,
		    represented = NULL, representative_info_provided = NULL, in_care_affidavit = NULL, evidence_type = NULL,
		    disposed_at = $1, updated_at = NOW(), updated_by = 'safe-connections-disposal', version = version + 1
		WHERE case_id IN (SELECT case_id FROM customer.safe_connections_cases
		                  WHERE dispose_after <= $1 AND (retain_until IS NULL OR retain_until <= $1)
		                    AND disposed_at IS NULL ORDER BY dispose_after LIMIT $2
		                  FOR UPDATE SKIP LOCKED)
		RETURNING case_id::text, tenant_id::text`, now, limit)
	if err != nil {
		return nil, fmt.Errorf("safe connections disposal: %w", err)
	}
	out := []sc.Case{}
	for rows.Next() {
		var c sc.Case
		if err := rows.Scan(&c.CaseID, &c.TenantID); err != nil {
			rows.Close()
			return nil, fmt.Errorf("safe connections disposal scan: %w", err)
		}
		out = append(out, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, c := range out {
		if _, err := db.Exec(ctx, `DELETE FROM customer.safe_connections_case_lines WHERE case_id = $1::uuid`, c.CaseID); err != nil {
			return nil, fmt.Errorf("safe connections disposal lines: %w", err)
		}
	}
	return out, nil
}

func (r *SafeConnectionsRepository) SetEvidenceID(ctx context.Context, tenantID, caseID, evidenceID string) error {
	tag, err := GetQueryer(ctx, r.pool).Exec(ctx, `UPDATE customer.safe_connections_cases SET evidence_id = $3
		WHERE case_id = $1::uuid AND tenant_id = $2::uuid`, caseID, tenantID, evidenceID)
	if err != nil {
		return fmt.Errorf("safe connections evidence id: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("safe connections evidence id: case %s not found", caseID)
	}
	return nil
}
