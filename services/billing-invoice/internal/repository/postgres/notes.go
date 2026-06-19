package postgres

import (
	"context"
	"fmt"

	"github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/billing"
)

func (r *invoiceRepository) CreateCreditNote(ctx context.Context, n *billing.CreditNote) error {
	queryer := GetQueryer(ctx, r.pool)
	_, err := queryer.Exec(ctx, `
		INSERT INTO billing.credit_notes (
			credit_note_id, tenant_id, brand_id, data_residency_region,
			invoice_id, credit_note_number, reason_code, reason_description,
			amount_minor_units, tax_credit_minor_units, total_credit_minor_units, currency_code,
			status, tax_decision_id, evidence_id, correlation_id, issued_at, version
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,NOW(),$17)
	`,
		n.CreditNoteID, n.TenantID, n.BrandID, n.DataResidencyRegion,
		n.InvoiceID, n.CreditNoteNumber, n.ReasonCode, nullString(n.ReasonDescription),
		n.AmountMinorUnits, n.TaxCreditMinorUnits, n.TotalCreditMinorUnits, n.CurrencyCode,
		n.Status, nullString(n.TaxDecisionID), nullString(n.EvidenceID), nullString(n.CorrelationID), n.Version,
	)
	if err != nil {
		return fmt.Errorf("postgres.CreateCreditNote: %w", err)
	}
	return nil
}

func (r *invoiceRepository) ListCreditNotesByInvoice(ctx context.Context, tenantID, invoiceID string) ([]*billing.CreditNote, error) {
	queryer := GetQueryer(ctx, r.pool)
	rows, err := queryer.Query(ctx, `
		SELECT credit_note_id, tenant_id, brand_id, data_residency_region,
		       invoice_id, credit_note_number, reason_code, COALESCE(reason_description,''),
		       amount_minor_units, tax_credit_minor_units, total_credit_minor_units, currency_code,
		       status, COALESCE(tax_decision_id,''), COALESCE(evidence_id,''), COALESCE(correlation_id,''), issued_at, version
		FROM billing.credit_notes
		WHERE tenant_id = $1 AND invoice_id = $2
		ORDER BY issued_at DESC`, tenantID, invoiceID)
	if err != nil {
		return nil, fmt.Errorf("postgres.ListCreditNotesByInvoice: %w", err)
	}
	defer rows.Close()

	var notes []*billing.CreditNote
	for rows.Next() {
		var n billing.CreditNote
		if err := rows.Scan(
			&n.CreditNoteID, &n.TenantID, &n.BrandID, &n.DataResidencyRegion,
			&n.InvoiceID, &n.CreditNoteNumber, &n.ReasonCode, &n.ReasonDescription,
			&n.AmountMinorUnits, &n.TaxCreditMinorUnits, &n.TotalCreditMinorUnits, &n.CurrencyCode,
			&n.Status, &n.TaxDecisionID, &n.EvidenceID, &n.CorrelationID, &n.IssuedAt, &n.Version,
		); err != nil {
			return nil, fmt.Errorf("postgres.ListCreditNotesByInvoice scan: %w", err)
		}
		notes = append(notes, &n)
	}
	return notes, rows.Err()
}

func (r *invoiceRepository) CreateDebitNote(ctx context.Context, n *billing.DebitNote) error {
	queryer := GetQueryer(ctx, r.pool)
	_, err := queryer.Exec(ctx, `
		INSERT INTO billing.debit_notes (
			debit_note_id, tenant_id, brand_id, data_residency_region,
			invoice_id, debit_note_number, reason_code, reason_description,
			amount_minor_units, tax_debit_minor_units, total_debit_minor_units, currency_code,
			status, tax_decision_id, evidence_id, correlation_id, issued_at, version
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,NOW(),$17)
	`,
		n.DebitNoteID, n.TenantID, n.BrandID, n.DataResidencyRegion,
		n.InvoiceID, n.DebitNoteNumber, n.ReasonCode, nullString(n.ReasonDescription),
		n.AmountMinorUnits, n.TaxDebitMinorUnits, n.TotalDebitMinorUnits, n.CurrencyCode,
		n.Status, nullString(n.TaxDecisionID), nullString(n.EvidenceID), nullString(n.CorrelationID), n.Version,
	)
	if err != nil {
		return fmt.Errorf("postgres.CreateDebitNote: %w", err)
	}
	return nil
}

func (r *invoiceRepository) ListDebitNotesByInvoice(ctx context.Context, tenantID, invoiceID string) ([]*billing.DebitNote, error) {
	queryer := GetQueryer(ctx, r.pool)
	rows, err := queryer.Query(ctx, `
		SELECT debit_note_id, tenant_id, brand_id, data_residency_region,
		       invoice_id, debit_note_number, reason_code, COALESCE(reason_description,''),
		       amount_minor_units, tax_debit_minor_units, total_debit_minor_units, currency_code,
		       status, COALESCE(tax_decision_id,''), COALESCE(evidence_id,''), COALESCE(correlation_id,''), issued_at, version
		FROM billing.debit_notes
		WHERE tenant_id = $1 AND invoice_id = $2
		ORDER BY issued_at DESC`, tenantID, invoiceID)
	if err != nil {
		return nil, fmt.Errorf("postgres.ListDebitNotesByInvoice: %w", err)
	}
	defer rows.Close()

	var notes []*billing.DebitNote
	for rows.Next() {
		var n billing.DebitNote
		if err := rows.Scan(
			&n.DebitNoteID, &n.TenantID, &n.BrandID, &n.DataResidencyRegion,
			&n.InvoiceID, &n.DebitNoteNumber, &n.ReasonCode, &n.ReasonDescription,
			&n.AmountMinorUnits, &n.TaxDebitMinorUnits, &n.TotalDebitMinorUnits, &n.CurrencyCode,
			&n.Status, &n.TaxDecisionID, &n.EvidenceID, &n.CorrelationID, &n.IssuedAt, &n.Version,
		); err != nil {
			return nil, fmt.Errorf("postgres.ListDebitNotesByInvoice scan: %w", err)
		}
		notes = append(notes, &n)
	}
	return notes, rows.Err()
}
