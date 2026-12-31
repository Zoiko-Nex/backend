package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/billing"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

func (r *recurringRepository) AddBillDetails(ctx context.Context, d *dom.BillDetails) error {
	err := r.q(ctx).QueryRow(ctx, `INSERT INTO billing.bill_details (tenant_id, brand_id, details_version, brand_name, legal_name, address,
			support_phone, support_email, website, note, published_by, reason, logo)
		VALUES ($1, $2, (SELECT COALESCE(MAX(details_version), 0) + 1 FROM billing.bill_details WHERE tenant_id = $1 AND brand_id = $2),
			$3, $4, $5, $6, $7, $8, $9, $10, $11, COALESCE($12, ''::bytea)) RETURNING details_id, details_version, created_at`,
		d.TenantID, d.BrandID, d.BrandName, d.LegalName, d.Address, d.SupportPhone, d.SupportEmail, d.Website, d.Note, d.PublishedBy, d.Reason, d.Logo).
		Scan(&d.ID, &d.Version, &d.CreatedAt)
	if isUnique(err) {
		return dom.ErrVersionConflict
	}
	return err
}

func (r *recurringRepository) BillDetails(ctx context.Context, tenantID, brandID string) ([]dom.BillDetails, error) {
	rows, err := r.q(ctx).Query(ctx, `SELECT details_id, tenant_id, brand_id, details_version, brand_name, legal_name, address,
			support_phone, support_email, website, note, published_by, reason, created_at, logo
		FROM billing.bill_details WHERE tenant_id = $1 AND brand_id = $2 ORDER BY details_version DESC`, tenantID, brandID)
	return collect(rows, err, func(row rowScanner) (dom.BillDetails, error) {
		var d dom.BillDetails
		return d, row.Scan(&d.ID, &d.TenantID, &d.BrandID, &d.Version, &d.BrandName, &d.LegalName, &d.Address,
			&d.SupportPhone, &d.SupportEmail, &d.Website, &d.Note, &d.PublishedBy, &d.Reason, &d.CreatedAt, &d.Logo)
	})
}

func (r *recurringRepository) BillPDF(ctx context.Context, tenantID, invoiceID string) ([]byte, error) {
	return r.kept(ctx, `SELECT pdf FROM billing.invoice_documents WHERE tenant_id = $1 AND invoice_id = $2`, tenantID, invoiceID)
}

func (r *recurringRepository) NotePDF(ctx context.Context, tenantID, noteID string) ([]byte, error) {
	return r.kept(ctx, `SELECT pdf FROM billing.note_documents WHERE tenant_id = $1 AND note_id = $2`, tenantID, noteID)
}

func (r *recurringRepository) KeepNotePDF(ctx context.Context, inv *billing.Invoice, n billing.Note, detailsID, sum string, pdf []byte) (bool, error) {
	tag, err := r.q(ctx).Exec(ctx, `INSERT INTO billing.note_documents (note_id, kind, tenant_id, data_residency_region, invoice_id, details_id, sha256, pdf)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8) ON CONFLICT (note_id) DO NOTHING`,
		n.ID, n.Kind, inv.TenantID, inv.DataResidencyRegion, inv.InvoiceID, detailsID, sum, pdf)
	return tag.RowsAffected() == 1, err
}

func (r *recurringRepository) kept(ctx context.Context, query, tenantID, id string) ([]byte, error) {
	var pdf []byte
	err := r.q(ctx).QueryRow(ctx, query, tenantID, id).Scan(&pdf)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return pdf, err
}

func (r *recurringRepository) KeepBillPDF(ctx context.Context, tenantID, region, invoiceID, detailsID, sum string, pdf []byte) (bool, error) {
	tag, err := r.q(ctx).Exec(ctx, `INSERT INTO billing.invoice_documents (tenant_id, data_residency_region, invoice_id, details_id, sha256, pdf)
		VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (invoice_id) DO NOTHING`, tenantID, region, invoiceID, detailsID, sum, pdf)
	return tag.RowsAffected() == 1, err
}

func (r *recurringRepository) BillsToEmail(ctx context.Context, tenantID, brandID string, since time.Time, after string, limit int) ([]dom.EmailDue, error) {
	rows, err := r.q(ctx).Query(ctx, `SELECT i.invoice_id::text, COALESCE(e.status, '')
		FROM billing.invoices i LEFT JOIN billing.bill_emails e ON e.tenant_id = i.tenant_id AND e.invoice_id = i.invoice_id
		WHERE i.tenant_id = $1 AND i.brand_id = $2 AND i.status = 'ISSUED' AND i.issued_at >= $3
			AND i.invoice_id > COALESCE(NULLIF($4, '')::uuid, '00000000-0000-0000-0000-000000000000')
			AND e.status IS DISTINCT FROM 'ACCEPTED'
		ORDER BY i.invoice_id LIMIT $5`, tenantID, brandID, since, after, limit)
	return collect(rows, err, func(row rowScanner) (dom.EmailDue, error) {
		var d dom.EmailDue
		return d, row.Scan(&d.InvoiceID, &d.Status)
	})
}

func (r *recurringRepository) SaveBillEmail(ctx context.Context, tenantID, region, invoiceID, askedBy string, e dom.BillEmail) error {
	return r.saveEmail(ctx, "billing.bill_emails", "invoice_id", tenantID, region, invoiceID, askedBy, e)
}

func (r *recurringRepository) SaveCreditNoteEmail(ctx context.Context, tenantID, region, noteID, askedBy string, e dom.BillEmail) error {
	return r.saveEmail(ctx, "billing.credit_note_emails", "credit_note_id", tenantID, region, noteID, askedBy, e)
}

func (r *recurringRepository) saveEmail(ctx context.Context, table, key, tenantID, region, id, askedBy string, e dom.BillEmail) error {
	_, err := r.q(ctx).Exec(ctx, `INSERT INTO `+table+` AS t (`+key+`, tenant_id, data_residency_region, message_id, status, reason, accepted_at, asked_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8) ON CONFLICT (`+key+`) DO UPDATE
		SET message_id = EXCLUDED.message_id, status = EXCLUDED.status, reason = EXCLUDED.reason, accepted_at = EXCLUDED.accepted_at, updated_at = NOW()
		WHERE t.tenant_id = EXCLUDED.tenant_id`,
		id, tenantID, region, e.MessageID, e.Status, e.Reason, e.AcceptedAt, askedBy)
	return err
}

func (r *recurringRepository) CreditNotesToEmail(ctx context.Context, tenantID, brandID string, since time.Time, after string, limit int) ([]dom.EmailDue, error) {
	rows, err := r.q(ctx).Query(ctx, `SELECT n.invoice_id::text, n.credit_note_id::text, COALESCE(e.status, '')
		FROM billing.credit_notes n JOIN billing.invoices i ON i.tenant_id = n.tenant_id AND i.invoice_id = n.invoice_id
			LEFT JOIN billing.credit_note_emails e ON e.tenant_id = n.tenant_id AND e.credit_note_id = n.credit_note_id
		WHERE n.tenant_id = $1 AND i.brand_id = $2 AND n.status <> 'VOIDED' AND n.issued_at >= $3
			AND n.credit_note_id > COALESCE(NULLIF($4, '')::uuid, '00000000-0000-0000-0000-000000000000')
			AND e.status IS DISTINCT FROM 'ACCEPTED'
		ORDER BY n.credit_note_id LIMIT $5`, tenantID, brandID, since, after, limit)
	return collect(rows, err, func(row rowScanner) (dom.EmailDue, error) {
		var d dom.EmailDue
		return d, row.Scan(&d.InvoiceID, &d.NoteID, &d.Status)
	})
}
