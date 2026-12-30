package postgres

import (
	"context"
	"errors"

	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

const reversalColumns = `reversal_id, tenant_id, brand_id, data_residency_region, invoice_id, invoice_number, payment_id, reference,
	amount_minor_units, currency_code, reported_at, status, bill, discount_month, reason, decided_by, decided_at, evidence_id,
	COALESCE(credit_note_id::text, ''), created_at`

func scanReversal(row rowScanner) (dom.Reversal, error) {
	var v dom.Reversal
	return v, row.Scan(&v.ID, &v.TenantID, &v.BrandID, &v.Region, &v.InvoiceID, &v.InvoiceNumber, &v.PaymentID, &v.Reference,
		&v.Amount, &v.CurrencyCode, &v.ReportedAt, &v.Status, &v.Bill, &v.DiscountMonth, &v.Reason, &v.DecidedBy, &v.DecidedAt,
		&v.EvidenceID, &v.CreditNoteID, &v.CreatedAt)
}

func (r *recurringRepository) AddReversal(ctx context.Context, v *dom.Reversal) (bool, error) {
	added, err := scanReversal(r.q(ctx).QueryRow(ctx, `INSERT INTO billing.payment_reversals (tenant_id, brand_id, data_residency_region,
			invoice_id, invoice_number, payment_id, reference, amount_minor_units, currency_code, reported_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) ON CONFLICT DO NOTHING RETURNING `+reversalColumns,
		v.TenantID, v.BrandID, v.Region, v.InvoiceID, v.InvoiceNumber, v.PaymentID, v.Reference, v.Amount, v.CurrencyCode, v.ReportedAt))
	switch {
	case errors.Is(found(err), dom.ErrNotFound):
		return false, nil
	case err != nil:
		return false, err
	}
	*v = added
	return true, nil
}

func (r *recurringRepository) GetReversal(ctx context.Context, tenantID, id string) (*dom.Reversal, error) {
	v, err := scanReversal(r.q(ctx).QueryRow(ctx, `SELECT `+reversalColumns+` FROM billing.payment_reversals
		WHERE tenant_id = $1 AND reversal_id = $2`, tenantID, id))
	return &v, found(err)
}

func (r *recurringRepository) LockReversal(ctx context.Context, tenantID, id string) (*dom.Reversal, error) {
	v, err := scanReversal(r.q(ctx).QueryRow(ctx, `SELECT `+reversalColumns+` FROM billing.payment_reversals
		WHERE tenant_id = $1 AND reversal_id = $2 FOR UPDATE`, tenantID, id))
	return &v, found(err)
}

func (r *recurringRepository) DecideReversal(ctx context.Context, v *dom.Reversal) error {
	tag, err := r.q(ctx).Exec(ctx, `UPDATE billing.payment_reversals SET status = $3, bill = $4, discount_month = $5, reason = $6,
			decided_by = $7, decided_at = $8, evidence_id = $9, credit_note_id = NULLIF($10, '')::uuid, updated_at = NOW()
		WHERE tenant_id = $1 AND reversal_id = $2 AND status = 'OPEN'`,
		v.TenantID, v.ID, v.Status, v.Bill, v.DiscountMonth, v.Reason, v.DecidedBy, v.DecidedAt, v.EvidenceID, v.CreditNoteID)
	return one(tag, err, dom.ErrConflict)
}

func (r *recurringRepository) ListReversals(ctx context.Context, tenantID, invoiceID, status string, limit, offset int) ([]dom.Reversal, error) {
	rows, err := r.q(ctx).Query(ctx, `SELECT `+reversalColumns+` FROM billing.payment_reversals
		WHERE tenant_id = $1 AND ($2 = '' OR invoice_id::text = $2) AND ($3 = '' OR status = $3)
		ORDER BY created_at DESC, reversal_id LIMIT $4 OFFSET $5`, tenantID, invoiceID, status, limit, offset)
	return collect(rows, err, scanReversal)
}
