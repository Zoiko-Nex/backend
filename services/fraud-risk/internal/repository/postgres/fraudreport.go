package postgres

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	dom "zoikonex/fraud-risk/internal/domain/fraudreport"
)

type fraudReportRepository struct{ pool *pgxpool.Pool }

func NewFraudReportRepository(pool *pgxpool.Pool) dom.Repository {
	return &fraudReportRepository{pool: pool}
}

const reportFormColumns = `form_id::text, tenant_id::text, brand_id::text, brand_name, help_phone, help_email, enabled, updated_at, updated_by`

func (r *fraudReportRepository) PutForm(ctx context.Context, f *dom.Form) error {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `
		INSERT INTO fraud.report_forms (tenant_id, brand_id, brand_name, help_phone, help_email, enabled, created_by, updated_by)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $7)
		ON CONFLICT (tenant_id, brand_id) DO UPDATE SET brand_name = EXCLUDED.brand_name, help_phone = EXCLUDED.help_phone,
			help_email = EXCLUDED.help_email, enabled = EXCLUDED.enabled, updated_by = EXCLUDED.updated_by, updated_at = NOW()
		RETURNING `+reportFormColumns, f.TenantID, f.BrandID, f.BrandName, f.HelpPhone, f.HelpEmail, f.Enabled, f.UpdatedBy)
	if err != nil {
		return err
	}
	*f, err = pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[dom.Form])
	return err
}

func (r *fraudReportRepository) Forms(ctx context.Context, tenantID string) ([]dom.Form, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `SELECT `+reportFormColumns+` FROM fraud.report_forms WHERE tenant_id = $1::uuid ORDER BY brand_name`, tenantID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[dom.Form])
}

// OpenForm is asked by the public, who have no tenant: the form names it.
func (r *fraudReportRepository) OpenForm(ctx context.Context, formID string) (*dom.Form, error) {
	if _, err := uuid.Parse(formID); err != nil {
		return nil, dom.ErrFormNotFound
	}
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `SELECT `+reportFormColumns+` FROM fraud.report_forms WHERE form_id = $1::uuid AND enabled`, formID)
	if err != nil {
		return nil, err
	}
	f, err := pgx.CollectExactlyOneRow(rows, pgx.RowToAddrOfStructByPos[dom.Form])
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, dom.ErrFormNotFound
	}
	return f, err
}

func (r *fraudReportRepository) Sent(ctx context.Context, tenantID, formID, submissionID string) (string, error) {
	var ref string
	err := GetQueryer(ctx, r.pool).QueryRow(ctx, `SELECT reference FROM fraud.reports WHERE tenant_id = $1::uuid AND form_id = $2::uuid AND submission_id = $3::uuid`,
		tenantID, formID, submissionID).Scan(&ref)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return ref, err
}

func (r *fraudReportRepository) Create(ctx context.Context, p *dom.Report) error {
	_, err := GetQueryer(ctx, r.pool).Exec(ctx, `
		INSERT INTO fraud.reports (fraud_case_id, tenant_id, form_id, submission_id, reference, kind, happened_on, contact_token, line_token, documents_wanted)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5, $6, NULLIF($7::text, '')::date, $8::uuid, NULLIF($9::text, '')::uuid, $10)`,
		p.CaseID, p.TenantID, p.FormID, p.SubmissionID, p.Reference, p.Kind, p.HappenedOn, p.ContactToken, p.LineToken, p.DocumentsWanted)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" && pg.ConstraintName == "reports_submission_id_key" {
		return dom.ErrDuplicate
	}
	return err
}

func (r *fraudReportRepository) Get(ctx context.Context, tenantID, caseID string) (*dom.Report, error) {
	if _, err := uuid.Parse(caseID); err != nil {
		return nil, dom.ErrReportNotFound
	}
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `
		SELECT p.fraud_case_id::text, p.tenant_id::text, p.form_id::text, p.submission_id::text, p.reference, f.brand_name, p.kind,
			COALESCE(p.happened_on::text, ''), p.contact_token::text, COALESCE(p.line_token::text, ''), p.documents_wanted,
			p.documents_given_at, COALESCE(p.documents_given_by, ''), p.created_at
		FROM fraud.reports p JOIN fraud.report_forms f ON f.form_id = p.form_id AND f.tenant_id = p.tenant_id
		WHERE p.tenant_id = $1::uuid AND p.fraud_case_id = $2::uuid`, tenantID, caseID)
	if err != nil {
		return nil, err
	}
	p, err := pgx.CollectExactlyOneRow(rows, pgx.RowToAddrOfStructByPos[dom.Report])
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, dom.ErrReportNotFound
	}
	return p, err
}

func (r *fraudReportRepository) RecordView(ctx context.Context, tenantID, caseID, actor string) error {
	_, err := GetQueryer(ctx, r.pool).Exec(ctx, `INSERT INTO fraud.report_contact_views (tenant_id, fraud_case_id, viewed_by) VALUES ($1::uuid, $2::uuid, $3)`, tenantID, caseID, actor)
	return err
}

func (r *fraudReportRepository) GiveDocuments(ctx context.Context, tenantID, caseID, actor string) error {
	tag, err := GetQueryer(ctx, r.pool).Exec(ctx, `UPDATE fraud.reports SET documents_given_at = NOW(), documents_given_by = $3
		WHERE tenant_id = $1::uuid AND fraud_case_id = $2::uuid AND documents_wanted AND documents_given_at IS NULL`, tenantID, caseID, actor)
	if err == nil && tag.RowsAffected() == 0 {
		return dom.ErrNoDocuments
	}
	return err
}
