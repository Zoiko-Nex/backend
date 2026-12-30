package postgres

import (
	"context"
	"encoding/json"
	"fmt"

	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

func (r *recurringRepository) AddRefundPolicy(ctx context.Context, p *dom.RefundPolicy) error {
	rules, err := json.Marshal(p.Rules)
	if err != nil {
		return err
	}
	err = r.q(ctx).QueryRow(ctx, `INSERT INTO billing.refund_policies (tenant_id, brand_id, policy_version, effective_from, rules,
			disclosure, terms_reference, second_person_required, published_by, reason)
		VALUES ($1, $2, (SELECT COALESCE(MAX(policy_version), 0) + 1 FROM billing.refund_policies WHERE tenant_id = $1 AND brand_id = $2),
			$3::text::date, $4, $5, $6, $7, $8, $9) RETURNING policy_id, policy_version, created_at`,
		p.TenantID, p.BrandID, p.EffectiveFrom, rules, p.Disclosure, p.TermsReference, p.SecondPersonRequired, p.PublishedBy, p.Reason).
		Scan(&p.ID, &p.Version, &p.CreatedAt)
	if isUnique(err) {
		return dom.ErrVersionConflict
	}
	return err
}

func (r *recurringRepository) RefundPolicies(ctx context.Context, tenantID, brandID string) ([]dom.RefundPolicy, error) {
	rows, err := r.q(ctx).Query(ctx, `SELECT policy_id, tenant_id, brand_id, policy_version, effective_from::text, rules, disclosure,
			terms_reference, second_person_required, published_by, reason, withdrawn_by, withdrawn_reason, withdrawn_at, created_at
		FROM billing.refund_policies WHERE tenant_id = $1 AND brand_id = $2 ORDER BY policy_version DESC`, tenantID, brandID)
	return collect(rows, err, func(row rowScanner) (dom.RefundPolicy, error) {
		var p dom.RefundPolicy
		var rules []byte
		if err := row.Scan(&p.ID, &p.TenantID, &p.BrandID, &p.Version, &p.EffectiveFrom, &rules, &p.Disclosure, &p.TermsReference,
			&p.SecondPersonRequired, &p.PublishedBy, &p.Reason, &p.WithdrawnBy, &p.WithdrawnReason, &p.WithdrawnAt, &p.CreatedAt); err != nil {
			return p, err
		}
		return p, json.Unmarshal(rules, &p.Rules)
	})
}

func (r *recurringRepository) WithdrawRefundPolicy(ctx context.Context, p *dom.RefundPolicy) error {
	tag, err := r.q(ctx).Exec(ctx, `UPDATE billing.refund_policies SET withdrawn_by = $3, withdrawn_reason = $4, withdrawn_at = $5
		WHERE tenant_id = $1 AND policy_id = $2 AND withdrawn_at IS NULL`, p.TenantID, p.ID, p.WithdrawnBy, p.WithdrawnReason, p.WithdrawnAt)
	return one(tag, err, dom.ErrConflict)
}

// liveRefunds are the refunds that hold money: all but the refused ones.
const liveRefunds = `f.status IN ('PENDING','APPROVED','PAID')`

func (r *recurringRepository) BillPayments(ctx context.Context, tenantID, invoiceID string) ([]dom.BillPayment, error) {
	rows, err := r.q(ctx).Query(ctx, `SELECT s.payment_id, SUM(s.amount_minor_units)::bigint, MIN(s.occurred_at),
			(SUM(s.amount_minor_units) - COALESCE((SELECT SUM(f.amount_minor_units) FROM billing.bill_refunds f
				WHERE f.tenant_id = $1 AND f.invoice_id = $2 AND f.payment_id = s.payment_id AND `+liveRefunds+`), 0)
				- COALESCE((SELECT SUM(v.amount_minor_units) FROM billing.payment_reversals v
				WHERE v.tenant_id = $1 AND v.invoice_id = $2 AND v.payment_id = s.payment_id AND v.status <> 'TENANT_WON'), 0))::bigint
		FROM billing.invoice_receipts s
		WHERE s.tenant_id = $1 AND s.invoice_id = $2 AND s.kind = 'SETTLEMENT' AND s.payment_id IS NOT NULL
		GROUP BY s.payment_id ORDER BY MIN(s.occurred_at), s.payment_id`, tenantID, invoiceID)
	return collect(rows, err, func(row rowScanner) (dom.BillPayment, error) {
		var p dom.BillPayment
		return p, row.Scan(&p.PaymentID, &p.Amount, &p.PaidAt, &p.Left)
	})
}

func (r *recurringRepository) RefundTaken(ctx context.Context, tenantID, invoiceID, subscriptionID string) (int64, error) {
	var n int64
	err := r.q(ctx).QueryRow(ctx, `SELECT COALESCE(SUM(f.amount_minor_units), 0)::bigint FROM billing.bill_refunds f
		WHERE f.tenant_id = $1 AND f.invoice_id = $2 AND `+liveRefunds+`
			AND ($3 = '' OR f.subscription_id IS NULL OR f.subscription_id::text = $3)`, tenantID, invoiceID, subscriptionID).Scan(&n)
	return n, err
}

const refundColumns = `bill_refund_id, tenant_id, brand_id, data_residency_region, invoice_id, invoice_number, payment_id,
	COALESCE(subscription_id::text, ''), reference, refund_case, COALESCE(policy_id::text, ''), allowed_minor_units, amount_minor_units,
	currency_code, COALESCE(service_ended_on::text, ''), reason, proof, exception_reason, status, status_note, requested_by, decided_by,
	decided_at, decision_note, evidence_id, COALESCE(credit_note_id::text, ''), paid_at, created_at`

func scanRefund(row rowScanner) (dom.BillRefund, error) {
	var x dom.BillRefund
	return x, row.Scan(&x.ID, &x.TenantID, &x.BrandID, &x.Region, &x.InvoiceID, &x.InvoiceNumber, &x.PaymentID, &x.SubscriptionID,
		&x.Reference, &x.Case, &x.PolicyID, &x.Allowed, &x.Amount, &x.CurrencyCode, &x.ServiceEndedOn, &x.Reason, &x.Proof,
		&x.ExceptionReason, &x.Status, &x.StatusNote, &x.RequestedBy, &x.DecidedBy, &x.DecidedAt, &x.DecisionNote, &x.EvidenceID,
		&x.CreditNoteID, &x.PaidAt, &x.CreatedAt)
}

func (r *recurringRepository) AddRefund(ctx context.Context, x *dom.BillRefund) error {
	err := r.q(ctx).QueryRow(ctx, `INSERT INTO billing.bill_refunds (tenant_id, brand_id, data_residency_region, invoice_id, invoice_number,
			payment_id, subscription_id, reference, refund_case, policy_id, allowed_minor_units, amount_minor_units, currency_code,
			service_ended_on, reason, proof, exception_reason, status, requested_by)
		VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7, '')::uuid, $8, $9, NULLIF($10, '')::uuid, $11, $12, $13, NULLIF($14, '')::date,
			$15, $16, $17, 'PENDING', $18) RETURNING bill_refund_id, status, created_at`,
		x.TenantID, x.BrandID, x.Region, x.InvoiceID, x.InvoiceNumber, x.PaymentID, x.SubscriptionID, x.Reference, x.Case, x.PolicyID,
		x.Allowed, x.Amount, x.CurrencyCode, x.ServiceEndedOn, x.Reason, x.Proof, x.ExceptionReason, x.RequestedBy).
		Scan(&x.ID, &x.Status, &x.CreatedAt)
	if isUnique(err) {
		return fmt.Errorf("%w: this Idempotency-Key was already used for a refund", dom.ErrConflict)
	}
	return err
}

func (r *recurringRepository) LockRefund(ctx context.Context, tenantID, id string) (*dom.BillRefund, error) {
	x, err := scanRefund(r.q(ctx).QueryRow(ctx, `SELECT `+refundColumns+` FROM billing.bill_refunds
		WHERE tenant_id = $1 AND bill_refund_id = $2 FOR UPDATE`, tenantID, id))
	return &x, found(err)
}

func (r *recurringRepository) UpdateRefund(ctx context.Context, x *dom.BillRefund, from string) error {
	tag, err := r.q(ctx).Exec(ctx, `UPDATE billing.bill_refunds SET status = $4, status_note = $5, decided_by = $6, decided_at = $7,
			decision_note = $8, evidence_id = $9, credit_note_id = NULLIF($10, '')::uuid, paid_at = $11, updated_at = NOW()
		WHERE tenant_id = $1 AND bill_refund_id = $2 AND status = $3`, x.TenantID, x.ID, from, x.Status, x.StatusNote, x.DecidedBy,
		x.DecidedAt, x.DecisionNote, x.EvidenceID, x.CreditNoteID, x.PaidAt)
	return one(tag, err, dom.ErrConflict)
}

func (r *recurringRepository) ListRefunds(ctx context.Context, tenantID, invoiceID, status string, limit, offset int) ([]dom.BillRefund, error) {
	rows, err := r.q(ctx).Query(ctx, `SELECT `+refundColumns+` FROM billing.bill_refunds
		WHERE tenant_id = $1 AND ($2 = '' OR invoice_id::text = $2) AND ($3 = '' OR status = $3)
		ORDER BY created_at DESC, bill_refund_id LIMIT $4 OFFSET $5`, tenantID, invoiceID, status, limit, offset)
	return collect(rows, err, scanRefund)
}

// RestoreCycles also reopens an offer that had ended only because its months
// were used up. An offer the customer left stays ended.
func (r *recurringRepository) RestoreCycles(ctx context.Context, tenantID, invoiceID, refundID, reversalID string) (int64, error) {
	tag, err := r.q(ctx).Exec(ctx, `UPDATE billing.promotion_cycles SET restored_at = NOW(), restored_by_refund_id = NULLIF($3, '')::uuid,
			restored_by_reversal_id = NULLIF($4, '')::uuid
		WHERE tenant_id = $1 AND invoice_id = $2 AND counted_at IS NOT NULL AND restored_at IS NULL`, tenantID, invoiceID, refundID, reversalID)
	if err != nil || tag.RowsAffected() == 0 {
		return 0, err
	}
	_, err = r.q(ctx).Exec(ctx, `UPDATE billing.promotion_enrolments SET status = 'ACTIVE', end_reason = '', updated_at = NOW()
		WHERE tenant_id = $1 AND status = 'EXHAUSTED'
			AND enrolment_id IN (SELECT enrolment_id FROM billing.promotion_cycles WHERE tenant_id = $1 AND invoice_id = $2 AND restored_at IS NOT NULL)`,
		tenantID, invoiceID)
	return tag.RowsAffected(), err
}
