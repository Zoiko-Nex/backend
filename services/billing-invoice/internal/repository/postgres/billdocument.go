package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

func (r *recurringRepository) AddBillDetails(ctx context.Context, d *dom.BillDetails) error {
	err := r.q(ctx).QueryRow(ctx, `INSERT INTO billing.bill_details (tenant_id, brand_id, details_version, brand_name, legal_name, address,
			support_phone, support_email, website, note, published_by, reason)
		VALUES ($1, $2, (SELECT COALESCE(MAX(details_version), 0) + 1 FROM billing.bill_details WHERE tenant_id = $1 AND brand_id = $2),
			$3, $4, $5, $6, $7, $8, $9, $10, $11) RETURNING details_id, details_version, created_at`,
		d.TenantID, d.BrandID, d.BrandName, d.LegalName, d.Address, d.SupportPhone, d.SupportEmail, d.Website, d.Note, d.PublishedBy, d.Reason).
		Scan(&d.ID, &d.Version, &d.CreatedAt)
	if isUnique(err) {
		return dom.ErrVersionConflict
	}
	return err
}

func (r *recurringRepository) BillDetails(ctx context.Context, tenantID, brandID string) ([]dom.BillDetails, error) {
	rows, err := r.q(ctx).Query(ctx, `SELECT details_id, tenant_id, brand_id, details_version, brand_name, legal_name, address,
			support_phone, support_email, website, note, published_by, reason, created_at
		FROM billing.bill_details WHERE tenant_id = $1 AND brand_id = $2 ORDER BY details_version DESC`, tenantID, brandID)
	return collect(rows, err, func(row rowScanner) (dom.BillDetails, error) {
		var d dom.BillDetails
		return d, row.Scan(&d.ID, &d.TenantID, &d.BrandID, &d.Version, &d.BrandName, &d.LegalName, &d.Address,
			&d.SupportPhone, &d.SupportEmail, &d.Website, &d.Note, &d.PublishedBy, &d.Reason, &d.CreatedAt)
	})
}

func (r *recurringRepository) BillPDF(ctx context.Context, tenantID, invoiceID string) ([]byte, error) {
	var pdf []byte
	err := r.q(ctx).QueryRow(ctx, `SELECT pdf FROM billing.invoice_documents WHERE tenant_id = $1 AND invoice_id = $2`,
		tenantID, invoiceID).Scan(&pdf)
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
