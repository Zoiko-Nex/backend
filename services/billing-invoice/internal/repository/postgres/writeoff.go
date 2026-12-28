package postgres

import (
	"context"
	"fmt"

	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

func (r *recurringRepository) WriteOffSettings(ctx context.Context, tenantID string) (*dom.WriteOffSettings, error) {
	s := dom.WriteOffSettings{TenantID: tenantID}
	err := r.q(ctx).QueryRow(ctx, `SELECT approval_mode, super_admin_allowed, super_admin_until, updated_by, reason FROM billing.write_off_settings WHERE tenant_id = $1`,
		tenantID).Scan(&s.ApprovalMode, &s.SuperAdminAllowed, &s.SuperAdminUntil, &s.UpdatedBy, &s.Reason)
	return &s, found(err)
}

func (r *recurringRepository) SaveWriteOffSettings(ctx context.Context, s *dom.WriteOffSettings) error {
	_, err := r.q(ctx).Exec(ctx, `INSERT INTO billing.write_off_settings AS w (tenant_id, approval_mode, super_admin_allowed, super_admin_until, updated_by, reason)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (tenant_id) DO UPDATE SET approval_mode = $2, super_admin_allowed = $3, super_admin_until = $4,
			updated_by = $5, reason = $6, version = w.version + 1, updated_at = NOW()`,
		s.TenantID, s.ApprovalMode, s.SuperAdminAllowed, s.SuperAdminUntil, s.UpdatedBy, s.Reason)
	return err
}

const writeOffColumns = `write_off_id, tenant_id, brand_id, data_residency_region, invoice_id, invoice_number, reference, amount_minor_units,
	currency_code, reason, status, approval_mode, requested_by, decided_by, decided_at, decision_note, evidence_id, created_at,
	accounting_date::text, COALESCE(corrects_write_off_id::text, '')`

func scanWriteOff(row rowScanner) (dom.WriteOff, error) {
	var w dom.WriteOff
	return w, row.Scan(&w.ID, &w.TenantID, &w.BrandID, &w.Region, &w.InvoiceID, &w.InvoiceNumber, &w.Reference, &w.Amount,
		&w.CurrencyCode, &w.Reason, &w.Status, &w.ApprovalMode, &w.RequestedBy, &w.DecidedBy, &w.DecidedAt, &w.DecisionNote, &w.EvidenceID, &w.CreatedAt,
		&w.AccountingDate, &w.Corrects)
}

func (r *recurringRepository) AddWriteOff(ctx context.Context, w *dom.WriteOff) error {
	err := r.q(ctx).QueryRow(ctx, `INSERT INTO billing.write_offs (tenant_id, brand_id, data_residency_region, invoice_id, invoice_number,
			reference, amount_minor_units, currency_code, reason, status, approval_mode, requested_by, accounting_date, corrects_write_off_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 'PENDING', $10, $11, $12::date, NULLIF($13, '')::uuid) RETURNING write_off_id, status, created_at`,
		w.TenantID, w.BrandID, w.Region, w.InvoiceID, w.InvoiceNumber, w.Reference, w.Amount, w.CurrencyCode, w.Reason, w.ApprovalMode, w.RequestedBy, w.AccountingDate, w.Corrects).
		Scan(&w.ID, &w.Status, &w.CreatedAt)
	if isUnique(err) {
		return fmt.Errorf("%w: a write-off or correction of this bill is already waiting, this one was already corrected, or this Idempotency-Key was used", dom.ErrConflict)
	}
	return err
}

func (r *recurringRepository) LockWriteOff(ctx context.Context, tenantID, id string) (*dom.WriteOff, error) {
	w, err := scanWriteOff(r.q(ctx).QueryRow(ctx, `SELECT `+writeOffColumns+` FROM billing.write_offs
		WHERE tenant_id = $1 AND write_off_id = $2 FOR UPDATE`, tenantID, id))
	return &w, found(err)
}

func (r *recurringRepository) DecideWriteOff(ctx context.Context, w *dom.WriteOff) error {
	tag, err := r.q(ctx).Exec(ctx, `UPDATE billing.write_offs SET status = $3, decided_by = $4, decided_at = $5, decision_note = $6,
			evidence_id = $7, updated_at = NOW()
		WHERE tenant_id = $1 AND write_off_id = $2 AND status = 'PENDING'`,
		w.TenantID, w.ID, w.Status, w.DecidedBy, w.DecidedAt, w.DecisionNote, w.EvidenceID)
	return one(tag, err, dom.ErrConflict)
}

func (r *recurringRepository) ListWriteOffs(ctx context.Context, tenantID string, f dom.WriteOffFilter) ([]dom.WriteOff, error) {
	rows, err := r.q(ctx).Query(ctx, `SELECT `+writeOffColumns+` FROM billing.write_offs
		WHERE tenant_id = $1 AND ($2 = '' OR invoice_id::text = $2) AND ($3 = '' OR status = $3)
		  AND ($4 = '' OR accounting_date >= NULLIF($4, '')::date) AND ($5 = '' OR accounting_date <= NULLIF($5, '')::date)
		ORDER BY created_at DESC, write_off_id LIMIT $6 OFFSET $7`, tenantID, f.InvoiceID, f.Status, f.From, f.To, f.Limit, f.Offset)
	return collect(rows, err, scanWriteOff)
}
