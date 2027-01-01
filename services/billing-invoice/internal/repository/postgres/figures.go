package postgres

import (
	"context"
	"time"

	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

func (r *recurringRepository) Figures(ctx context.Context, tenantID, brandID string, start, end, today time.Time) (*dom.Figures, error) {
	rows, err := r.q(ctx).Query(ctx, `
		WITH bills AS (SELECT * FROM billing.invoices i WHERE tenant_id = $1::uuid AND brand_id = $2::uuid AND status = 'ISSUED' AND NOT `+internalBill("i")+`),
		facts (at, currency_code, bills, billed, tax, credited, debited, paid, paid_back, written_off) AS (
			SELECT issued_at, currency_code, 1, total_minor_units, tax_amount_minor_units, 0, 0, 0, 0, 0 FROM bills
			UNION ALL
			SELECT n.issued_at, n.currency_code, 0, 0, 0, n.total_credit_minor_units, 0, 0, 0, 0
			  FROM billing.credit_notes n JOIN bills b ON b.tenant_id = n.tenant_id AND b.invoice_id = n.invoice_id WHERE n.status <> 'VOIDED'
			UNION ALL
			SELECT n.issued_at, n.currency_code, 0, 0, 0, 0, n.total_debit_minor_units, 0, 0, 0
			  FROM billing.debit_notes n JOIN bills b ON b.tenant_id = n.tenant_id AND b.invoice_id = n.invoice_id WHERE n.status <> 'VOIDED'
			UNION ALL
			SELECT s.occurred_at, s.currency_code, 0, 0, 0, 0, 0,
			       CASE WHEN s.kind = 'SETTLEMENT' THEN s.amount_minor_units ELSE 0 END,
			       CASE WHEN s.kind IN ('REFUND','REVERSAL') THEN s.amount_minor_units ELSE 0 END,
			       CASE s.kind WHEN 'WRITE_OFF' THEN s.amount_minor_units WHEN 'WRITE_OFF_REVERSAL' THEN -s.amount_minor_units ELSE 0 END
			  FROM billing.invoice_receipts s JOIN bills b ON b.tenant_id = s.tenant_id AND b.invoice_id = s.invoice_id
		)
		SELECT to_char(at AT TIME ZONE 'UTC', 'YYYY-MM') AS month, currency_code, SUM(bills)::bigint, SUM(billed)::bigint, SUM(tax)::bigint,
		       SUM(credited)::bigint, SUM(debited)::bigint, SUM(paid)::bigint, SUM(paid_back)::bigint, SUM(written_off)::bigint
		FROM facts WHERE at >= $3 AND at < $4 GROUP BY 1, 2 ORDER BY 1, 2`, tenantID, brandID, start, end)
	months, err := collect(rows, err, func(row rowScanner) (m dom.MonthFigures, err error) {
		return m, row.Scan(&m.Month, &m.Currency, &m.Bills, &m.Billed, &m.Tax, &m.Credited, &m.Debited, &m.Paid, &m.PaidBack, &m.WrittenOff)
	})
	if err != nil {
		return nil, err
	}
	rows, err = r.q(ctx).Query(ctx, `
		WITH bills AS (SELECT * FROM billing.invoices i WHERE tenant_id = $1::uuid AND brand_id = $2::uuid AND status = 'ISSUED' AND NOT `+internalBill("i")+`),
		owed AS (SELECT currency_code, due - settled - written_off AS amount, COALESCE(due_date, issue_date) < $3::date AS late
			FROM (SELECT i.currency_code, i.due_date, i.issue_date, `+balanceColumns+` FROM bills i) b
			WHERE due - settled - written_off > 0),
		stands (currency_code, outstanding, overdue, unpaid, plans, monthly) AS (
			SELECT currency_code, amount, CASE WHEN late THEN amount ELSE 0 END, 1, 0, 0 FROM owed
			UNION ALL
			SELECT currency_code, 0, 0, 0, 1, amount_minor_units FROM billing.subscriptions
			 WHERE tenant_id = $1::uuid AND brand_id = $2::uuid AND status = 'ACTIVE' AND NOT internal)
		SELECT currency_code, SUM(outstanding)::bigint, SUM(overdue)::bigint, SUM(unpaid)::bigint, SUM(plans)::bigint, SUM(monthly)::bigint
		FROM stands GROUP BY 1 ORDER BY 1`, tenantID, brandID, today)
	now, err := collect(rows, err, func(row rowScanner) (n dom.NowFigures, err error) {
		return n, row.Scan(&n.Currency, &n.Outstanding, &n.Overdue, &n.UnpaidBills, &n.Plans, &n.Monthly)
	})
	if err != nil {
		return nil, err
	}
	f := &dom.Figures{Months: append([]dom.MonthFigures{}, months...), Now: append([]dom.NowFigures{}, now...)}
	err = r.q(ctx).QueryRow(ctx, `SELECT COUNT(*) FROM billing.subscriptions WHERE tenant_id = $1::uuid AND brand_id = $2::uuid AND status = 'ACTIVE' AND internal`,
		tenantID, brandID).Scan(&f.InternalPlans)
	return f, err
}
