package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

type recurringRepository struct{ pool *pgxpool.Pool }

func NewRecurringRepository(pool *pgxpool.Pool) dom.Repository {
	return &recurringRepository{pool: pool}
}

func (r *recurringRepository) q(ctx context.Context) Queryer { return GetQueryer(ctx, r.pool) }

func isUnique(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}

// one turns a single-row write into ErrX when nothing matched.
func one(tag pgconn.CommandTag, err, none error) error {
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return none
	}
	return nil
}

func found(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return dom.ErrNotFound
	}
	return err
}

// ─── Settings ────────────────────────────────────────────────────────────────

func (r *recurringRepository) SaveSettings(ctx context.Context, s *dom.Settings) error {
	_, err := r.q(ctx).Exec(ctx, `
		INSERT INTO billing.recurring_settings (tenant_id, brand_id, timezone, enabled, auto_issue, approved_by, reason)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (tenant_id, brand_id) DO UPDATE SET timezone = $3, enabled = $4, auto_issue = $5,
			approved_by = $6, reason = $7, version = recurring_settings.version + 1, updated_at = NOW()`,
		s.TenantID, s.BrandID, s.Timezone, s.Enabled, s.AutoIssue, s.ApprovedBy, s.Reason)
	return err
}

const settingsColumns = `tenant_id, brand_id, timezone, enabled, auto_issue, approved_by, reason`

func scanSettings(row rowScanner) (dom.Settings, error) {
	var s dom.Settings
	err := row.Scan(&s.TenantID, &s.BrandID, &s.Timezone, &s.Enabled, &s.AutoIssue, &s.ApprovedBy, &s.Reason)
	return s, err
}

func (r *recurringRepository) GetSettings(ctx context.Context, tenantID, brandID string) (*dom.Settings, error) {
	s, err := scanSettings(r.q(ctx).QueryRow(ctx, `SELECT `+settingsColumns+`
		FROM billing.recurring_settings WHERE tenant_id = $1 AND brand_id = $2`, tenantID, brandID))
	return &s, found(err)
}

// EnabledSettings reads every tenant's switched-on brands, for the scheduler.
func (r *recurringRepository) EnabledSettings(ctx context.Context) ([]dom.Settings, error) {
	rows, err := r.q(ctx).Query(ctx, `SELECT `+settingsColumns+`
		FROM billing.recurring_settings WHERE enabled ORDER BY tenant_id, brand_id`)
	return collect(rows, err, scanSettings)
}

func collect[T any](rows pgx.Rows, err error, scan func(rowScanner) (T, error)) ([]T, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []T
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// ─── Subscriptions ───────────────────────────────────────────────────────────

const subscriptionColumns = `subscription_id, tenant_id, brand_id, data_residency_region, jurisdiction_code,
	account_id, customer_id, line_reference, product_id, price_rule_id, plan_name, amount_minor_units,
	currency_code, tax_category, status, status_reason, started_on, next_bill_on, cancelled_at, version,
	correlation_id, created_by, updated_by, internal, billing_hold, hold_reason, billed_elsewhere_to`

func scanSubscription(row rowScanner) (dom.Subscription, error) {
	var s dom.Subscription
	err := row.Scan(&s.ID, &s.TenantID, &s.BrandID, &s.DataResidencyRegion, &s.JurisdictionCode,
		&s.AccountID, &s.CustomerID, &s.LineReference, &s.ProductID, &s.PriceRuleID, &s.PlanName, &s.AmountMinorUnits,
		&s.CurrencyCode, &s.TaxCategory, &s.Status, &s.StatusReason, &s.StartedOn, &s.NextBillOn, &s.CancelledAt, &s.Version,
		&s.CorrelationID, &s.CreatedBy, &s.UpdatedBy, &s.Internal, &s.BillingHold, &s.HoldReason, &s.BilledElsewhereTo)
	return s, err
}

func (r *recurringRepository) CreateSubscription(ctx context.Context, s *dom.Subscription) error {
	_, err := r.q(ctx).Exec(ctx, `
		INSERT INTO billing.subscriptions (`+subscriptionColumns+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26, $27)`,
		s.ID, s.TenantID, s.BrandID, s.DataResidencyRegion, s.JurisdictionCode,
		s.AccountID, s.CustomerID, s.LineReference, s.ProductID, s.PriceRuleID, s.PlanName, s.AmountMinorUnits,
		s.CurrencyCode, s.TaxCategory, s.Status, s.StatusReason, s.StartedOn, s.NextBillOn, s.CancelledAt, s.Version,
		s.CorrelationID, s.CreatedBy, s.UpdatedBy, s.Internal, s.BillingHold, s.HoldReason, s.BilledElsewhereTo)
	if isUnique(err) {
		return fmt.Errorf("%w: this line already has a running plan", dom.ErrConflict)
	}
	return err
}

func (r *recurringRepository) GetSubscription(ctx context.Context, tenantID, id string) (*dom.Subscription, error) {
	s, err := scanSubscription(r.q(ctx).QueryRow(ctx, `SELECT `+subscriptionColumns+`
		FROM billing.subscriptions WHERE tenant_id = $1 AND subscription_id = $2`, tenantID, id))
	return &s, found(err)
}

func (r *recurringRepository) GetSubscriptionForUpdate(ctx context.Context, tenantID, id string) (*dom.Subscription, error) {
	s, err := scanSubscription(r.q(ctx).QueryRow(ctx, `SELECT `+subscriptionColumns+`
		FROM billing.subscriptions WHERE tenant_id = $1 AND subscription_id = $2 FOR UPDATE`, tenantID, id))
	return &s, found(err)
}

func (r *recurringRepository) ListSubscriptions(ctx context.Context, tenantID, accountID string, limit, offset int) ([]dom.Subscription, error) {
	rows, err := r.q(ctx).Query(ctx, `SELECT `+subscriptionColumns+`
		FROM billing.subscriptions WHERE tenant_id = $1 AND ($2 = '' OR account_id = NULLIF($2, '')::uuid)
		ORDER BY created_at DESC, subscription_id LIMIT $3 OFFSET $4`, tenantID, accountID, limit, offset)
	return collect(rows, err, scanSubscription)
}

func (r *recurringRepository) UpdateSubscription(ctx context.Context, s *dom.Subscription) error {
	tag, err := r.q(ctx).Exec(ctx, `
		UPDATE billing.subscriptions SET product_id = $4, price_rule_id = $5, plan_name = $6, amount_minor_units = $7,
			tax_category = $8, status = $9, status_reason = $10, next_bill_on = $11, cancelled_at = $12,
			updated_by = $13, internal = $14, billing_hold = $15, hold_reason = $16, billed_elsewhere_to = $17, version = version + 1, updated_at = NOW()
		WHERE tenant_id = $1 AND subscription_id = $2 AND version = $3`,
		s.TenantID, s.ID, s.Version, s.ProductID, s.PriceRuleID, s.PlanName, s.AmountMinorUnits,
		s.TaxCategory, s.Status, s.StatusReason, s.NextBillOn, s.CancelledAt, s.UpdatedBy,
		s.Internal, s.BillingHold, s.HoldReason, s.BilledElsewhereTo)
	if err = one(tag, err, dom.ErrVersionConflict); err == nil {
		s.Version++
	}
	return err
}

func (r *recurringRepository) DuePeriods(ctx context.Context, tenantID, brandID string, upTo time.Time) ([]time.Time, error) {
	rows, err := r.q(ctx).Query(ctx, `SELECT DISTINCT next_bill_on FROM billing.subscriptions
		WHERE tenant_id = $1 AND brand_id = $2 AND status = 'ACTIVE' AND NOT billing_hold AND next_bill_on <= $3 ORDER BY 1`, tenantID, brandID, upTo)
	return collect(rows, err, func(row rowScanner) (t time.Time, err error) { err = row.Scan(&t); return })
}

func (r *recurringRepository) DueSubscriptions(ctx context.Context, tenantID, brandID string, period time.Time) ([]dom.Subscription, error) {
	rows, err := r.q(ctx).Query(ctx, `SELECT `+subscriptionColumns+` FROM billing.subscriptions
		WHERE tenant_id = $1 AND brand_id = $2 AND status = 'ACTIVE' AND NOT billing_hold AND next_bill_on = $3
		ORDER BY account_id, currency_code, created_at, subscription_id`, tenantID, brandID, period)
	return collect(rows, err, scanSubscription)
}

// ─── Promotions ──────────────────────────────────────────────────────────────

const promotionColumns = `p.promotion_id, p.tenant_id, p.brand_id, p.code, p.promotion_version, p.name, p.percent_bps,
	p.max_paid_cycles, p.product_ids::text[], p.combinable, p.enrol_from, p.enrol_until, p.terms_reference, p.status,
	p.approved_by, p.approved_at, p.created_by`

func promotionFields(p *dom.Promotion) []any {
	return []any{&p.ID, &p.TenantID, &p.BrandID, &p.Code, &p.Version, &p.Name, &p.PercentBps,
		&p.MaxPaidCycles, &p.ProductIDs, &p.Combinable, &p.EnrolFrom, &p.EnrolUntil, &p.TermsReference, &p.Status,
		&p.ApprovedBy, &p.ApprovedAt, &p.CreatedBy}
}

func scanPromotion(row rowScanner) (dom.Promotion, error) {
	var p dom.Promotion
	return p, row.Scan(promotionFields(&p)...)
}

func (r *recurringRepository) CreatePromotion(ctx context.Context, p *dom.Promotion) error {
	err := r.q(ctx).QueryRow(ctx, `
		INSERT INTO billing.promotions (promotion_id, tenant_id, brand_id, code, promotion_version, name, percent_bps,
			max_paid_cycles, product_ids, combinable, enrol_from, enrol_until, terms_reference, status, created_by)
		SELECT $1, $2::uuid, $3::uuid, $4::varchar, COALESCE(MAX(promotion_version), 0) + 1, $5, $6, $7, $8::text[]::uuid[], $9, $10, $11, $12, 'DRAFT', $13
		FROM billing.promotions WHERE tenant_id = $2::uuid AND brand_id = $3::uuid AND code = $4::varchar
		RETURNING promotion_version, status`,
		p.ID, p.TenantID, p.BrandID, p.Code, p.Name, p.PercentBps, p.MaxPaidCycles, p.ProductIDs,
		p.Combinable, p.EnrolFrom, p.EnrolUntil, p.TermsReference, p.CreatedBy).Scan(&p.Version, &p.Status)
	if isUnique(err) {
		return dom.ErrVersionConflict
	}
	return err
}

func (r *recurringRepository) GetPromotion(ctx context.Context, tenantID, id string) (*dom.Promotion, error) {
	p, err := scanPromotion(r.q(ctx).QueryRow(ctx, `SELECT `+promotionColumns+`
		FROM billing.promotions p WHERE p.tenant_id = $1 AND p.promotion_id = $2`, tenantID, id))
	return &p, found(err)
}

func (r *recurringRepository) ListPromotions(ctx context.Context, tenantID string) ([]dom.Promotion, error) {
	rows, err := r.q(ctx).Query(ctx, `SELECT `+promotionColumns+`
		FROM billing.promotions p WHERE p.tenant_id = $1 ORDER BY p.code, p.promotion_version DESC`, tenantID)
	return collect(rows, err, scanPromotion)
}

func (r *recurringRepository) SetPromotionStatus(ctx context.Context, p *dom.Promotion, from string) error {
	tag, err := r.q(ctx).Exec(ctx, `UPDATE billing.promotions
		SET status = $3, approved_by = $4, approved_at = $5, updated_at = NOW()
		WHERE tenant_id = $1 AND promotion_id = $2 AND status = $6`,
		p.TenantID, p.ID, p.Status, p.ApprovedBy, p.ApprovedAt, from)
	return one(tag, err, dom.ErrVersionConflict)
}

func (r *recurringRepository) Enrol(ctx context.Context, tenantID, promotionID, subscriptionID, actor string) error {
	_, err := r.q(ctx).Exec(ctx, `INSERT INTO billing.promotion_enrolments (tenant_id, promotion_id, subscription_id, enrolled_by)
		VALUES ($1, $2, $3, $4)`, tenantID, promotionID, subscriptionID, actor)
	if isUnique(err) {
		return fmt.Errorf("%w: the plan already joined this offer", dom.ErrConflict)
	}
	return err
}

// Enrolments lists a plan's offers with their paid and unpaid cycles. A
// cancelled invoice gives its cycle back.
func (r *recurringRepository) Enrolments(ctx context.Context, tenantID, subscriptionID string) ([]dom.Enrolment, error) {
	rows, err := r.q(ctx).Query(ctx, `
		SELECT e.enrolment_id, e.subscription_id, e.status, e.end_reason,
			(SELECT COUNT(*) FROM billing.promotion_cycles c WHERE c.tenant_id = e.tenant_id AND c.enrolment_id = e.enrolment_id
				AND c.counted_at IS NOT NULL AND c.restored_at IS NULL),
			(SELECT COUNT(*) FROM billing.promotion_cycles c
				JOIN billing.invoices i ON i.tenant_id = c.tenant_id AND i.invoice_id = c.invoice_id
				WHERE c.tenant_id = e.tenant_id AND c.enrolment_id = e.enrolment_id AND c.counted_at IS NULL
					AND i.status <> 'CANCELLED' AND i.payment_status IN ('UNPAID','PARTLY_PAID')),
			`+promotionColumns+`
		FROM billing.promotion_enrolments e
		JOIN billing.promotions p ON p.tenant_id = e.tenant_id AND p.promotion_id = e.promotion_id
		WHERE e.tenant_id = $1 AND e.subscription_id = $2
		ORDER BY e.enrolled_at, e.enrolment_id`, tenantID, subscriptionID)
	return collect(rows, err, func(row rowScanner) (dom.Enrolment, error) {
		var e dom.Enrolment
		return e, row.Scan(append([]any{&e.ID, &e.SubscriptionID, &e.Status, &e.EndReason, &e.PaidCycles, &e.Unpaid},
			promotionFields(&e.Promotion)...)...)
	})
}

func (r *recurringRepository) EndEnrolment(ctx context.Context, tenantID, enrolmentID, status, reason string) error {
	_, err := r.q(ctx).Exec(ctx, `UPDATE billing.promotion_enrolments SET status = $3, end_reason = $4, updated_at = NOW()
		WHERE tenant_id = $1 AND enrolment_id = $2 AND status = 'ACTIVE'`, tenantID, enrolmentID, status, reason)
	return err
}

func (r *recurringRepository) AddCycle(ctx context.Context, tenantID, enrolmentID, invoiceID string, discount int64) error {
	_, err := r.q(ctx).Exec(ctx, `INSERT INTO billing.promotion_cycles (tenant_id, enrolment_id, invoice_id, discount_minor_units)
		VALUES ($1, $2, $3, $4)`, tenantID, enrolmentID, invoiceID, discount)
	return err
}

func (r *recurringRepository) CountCycles(ctx context.Context, tenantID, invoiceID string) error {
	if _, err := r.q(ctx).Exec(ctx, `UPDATE billing.promotion_cycles SET counted_at = NOW()
		WHERE tenant_id = $1 AND invoice_id = $2 AND counted_at IS NULL`, tenantID, invoiceID); err != nil {
		return err
	}
	_, err := r.q(ctx).Exec(ctx, `
		UPDATE billing.promotion_enrolments e
		SET status = 'EXHAUSTED', end_reason = 'all paid cycles used', updated_at = NOW()
		FROM billing.promotions p
		WHERE e.tenant_id = $1 AND p.promotion_id = e.promotion_id AND e.status = 'ACTIVE'
			AND e.enrolment_id IN (SELECT enrolment_id FROM billing.promotion_cycles WHERE tenant_id = $1 AND invoice_id = $2)
			AND (SELECT COUNT(*) FROM billing.promotion_cycles c WHERE c.tenant_id = $1 AND c.enrolment_id = e.enrolment_id
				AND c.counted_at IS NOT NULL AND c.restored_at IS NULL) >= p.max_paid_cycles`, tenantID, invoiceID)
	return err
}

// ─── Bill runs ───────────────────────────────────────────────────────────────

func (r *recurringRepository) LockRun(ctx context.Context, tenantID, brandID string, fn func(ctx context.Context) error) error {
	conn, err := r.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	key := "bill-run:" + tenantID + ":" + brandID
	var ok bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtextextended($1, 0))`, key).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: a bill run for this brand is already working", dom.ErrConflict)
	}
	defer func() {
		// The lock belongs to the connection. If it cannot be released, close
		// the connection rather than return it to the pool still holding it.
		free := context.WithoutCancel(ctx)
		if _, err := conn.Exec(free, `SELECT pg_advisory_unlock(hashtextextended($1, 0))`, key); err != nil {
			_ = conn.Conn().Close(free)
		}
	}()
	return fn(ctx)
}

const runSelect = `SELECT r.bill_run_id, r.tenant_id, r.brand_id, r.period_start, r.status, r.created_by, r.approved_by, r.approved_at,
	(SELECT COUNT(*) FROM billing.bill_run_items i WHERE i.tenant_id = r.tenant_id AND i.bill_run_id = r.bill_run_id AND i.invoice_id IS NOT NULL),
	(SELECT COUNT(*) FROM billing.bill_run_items i WHERE i.tenant_id = r.tenant_id AND i.bill_run_id = r.bill_run_id AND i.invoice_id IS NULL)
	FROM billing.bill_runs r `

func scanRun(row rowScanner) (dom.Run, error) {
	var x dom.Run
	return x, row.Scan(&x.ID, &x.TenantID, &x.BrandID, &x.PeriodStart, &x.Status, &x.CreatedBy, &x.ApprovedBy, &x.ApprovedAt, &x.Invoices, &x.Failed)
}

func (r *recurringRepository) EnsureRun(ctx context.Context, tenantID, brandID string, period time.Time, actor string) (*dom.Run, error) {
	if _, err := r.q(ctx).Exec(ctx, `INSERT INTO billing.bill_runs (tenant_id, brand_id, period_start, created_by)
		VALUES ($1, $2, $3, $4) ON CONFLICT (tenant_id, brand_id, period_start) DO UPDATE
		SET status = 'PREPARING', updated_at = NOW()`, tenantID, brandID, period, actor); err != nil {
		return nil, err
	}
	x, err := scanRun(r.q(ctx).QueryRow(ctx, runSelect+`WHERE r.tenant_id = $1 AND r.brand_id = $2 AND r.period_start = $3`, tenantID, brandID, period))
	return &x, err
}

func (r *recurringRepository) GetRun(ctx context.Context, tenantID, id string) (*dom.Run, error) {
	x, err := scanRun(r.q(ctx).QueryRow(ctx, runSelect+`WHERE r.tenant_id = $1 AND r.bill_run_id = $2`, tenantID, id))
	if err != nil {
		return nil, found(err)
	}
	rows, err := r.q(ctx).Query(ctx, `
		SELECT b.account_id, b.currency_code, COALESCE(b.invoice_id::text, ''), COALESCE(i.invoice_number, ''),
			COALESCE(i.status, ''), COALESCE(i.total_minor_units, 0), b.error,
			COALESCE(e.status, ''), COALESCE(e.reason, '')
		FROM billing.bill_run_items b LEFT JOIN billing.invoices i ON i.tenant_id = b.tenant_id AND i.invoice_id = b.invoice_id
			LEFT JOIN billing.bill_emails e ON e.tenant_id = i.tenant_id AND e.invoice_id = i.invoice_id
		WHERE b.tenant_id = $1 AND b.bill_run_id = $2 ORDER BY b.invoice_id IS NOT NULL, i.invoice_number, b.account_id`, tenantID, id)
	x.Items, err = collect(rows, err, func(row rowScanner) (dom.RunItem, error) {
		var it dom.RunItem
		return it, row.Scan(&it.AccountID, &it.CurrencyCode, &it.InvoiceID, &it.InvoiceNumber, &it.InvoiceStatus, &it.TotalMinorUnits, &it.Error,
			&it.EmailStatus, &it.EmailReason)
	})
	return &x, err
}

func (r *recurringRepository) ListRuns(ctx context.Context, tenantID, brandID string) ([]dom.Run, error) {
	rows, err := r.q(ctx).Query(ctx, runSelect+`WHERE r.tenant_id = $1 AND ($2 = '' OR r.brand_id = NULLIF($2, '')::uuid)
		ORDER BY r.period_start DESC, r.brand_id LIMIT 60`, tenantID, brandID)
	return collect(rows, err, scanRun)
}

func (r *recurringRepository) OpenRuns(ctx context.Context, tenantID, brandID string) ([]dom.Run, error) {
	rows, err := r.q(ctx).Query(ctx, runSelect+`WHERE r.tenant_id = $1 AND r.brand_id = $2 AND r.status <> 'ISSUED'
		ORDER BY r.period_start`, tenantID, brandID)
	return collect(rows, err, scanRun)
}

func (r *recurringRepository) SetRunStatus(ctx context.Context, tenantID, id, status string) error {
	tag, err := r.q(ctx).Exec(ctx, `UPDATE billing.bill_runs SET status = $3, updated_at = NOW()
		WHERE tenant_id = $1 AND bill_run_id = $2`, tenantID, id, status)
	return one(tag, err, dom.ErrNotFound)
}

func (r *recurringRepository) ApproveRun(ctx context.Context, tenantID, id, approver string) error {
	tag, err := r.q(ctx).Exec(ctx, `UPDATE billing.bill_runs
		SET approved_by = $3::varchar, approved_at = CASE WHEN $3::varchar = '' THEN NULL ELSE NOW() END, updated_at = NOW()
		WHERE tenant_id = $1 AND bill_run_id = $2 AND ($3::varchar = '' OR status IN ('READY','NEEDS_ATTENTION'))`, tenantID, id, approver)
	return one(tag, err, dom.ErrRunNotReady)
}

func (r *recurringRepository) ClearRunErrors(ctx context.Context, tenantID, runID string) error {
	_, err := r.q(ctx).Exec(ctx, `DELETE FROM billing.bill_run_items
		WHERE tenant_id = $1 AND bill_run_id = $2 AND invoice_id IS NULL`, tenantID, runID)
	return err
}

func (r *recurringRepository) SaveRunItem(ctx context.Context, tenantID, runID string, it dom.RunItem) error {
	_, err := r.q(ctx).Exec(ctx, `INSERT INTO billing.bill_run_items (tenant_id, bill_run_id, account_id, currency_code, invoice_id, error)
		VALUES ($1, $2, $3, $4, $5, $6)`, tenantID, runID, it.AccountID, it.CurrencyCode, nullUUID(it.InvoiceID), it.Error)
	return err
}

func (r *recurringRepository) MarkBilled(ctx context.Context, tenantID, subscriptionID, invoiceID string, period time.Time) error {
	_, err := r.q(ctx).Exec(ctx, `INSERT INTO billing.billed_periods (tenant_id, subscription_id, invoice_id, period_start)
		VALUES ($1, $2, $3, $4)`, tenantID, subscriptionID, invoiceID, period)
	if isUnique(err) {
		return dom.ErrAlreadyBilled
	}
	return err
}

func (r *recurringRepository) NextInvoiceNumber(ctx context.Context, tenantID string, period time.Time) (string, error) {
	var n int
	err := r.q(ctx).QueryRow(ctx, `INSERT INTO billing.invoice_counters (tenant_id, period_start, last_number) VALUES ($1, $2, 1)
		ON CONFLICT (tenant_id, period_start) DO UPDATE SET last_number = invoice_counters.last_number + 1
		RETURNING last_number`, tenantID, period).Scan(&n)
	return fmt.Sprintf("INV-%s-%06d", period.Format("200601"), n), err
}

// ─── Receipts ────────────────────────────────────────────────────────────────

func (r *recurringRepository) AddReceipt(ctx context.Context, x *dom.Receipt) (bool, error) {
	tag, err := r.q(ctx).Exec(ctx, `INSERT INTO billing.invoice_receipts
			(tenant_id, invoice_id, kind, reference, amount_minor_units, currency_code, reason, evidence_id, created_by, occurred_at, payment_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, NULLIF($11, '')::uuid) ON CONFLICT (tenant_id, kind, reference) DO NOTHING`,
		x.TenantID, x.InvoiceID, x.Kind, x.Reference, x.AmountMinorUnits, x.CurrencyCode, x.Reason, x.EvidenceID, x.CreatedBy, x.OccurredAt, x.PaymentID)
	if err != nil || tag.RowsAffected() == 1 {
		return err == nil, err
	}
	var same bool
	err = r.q(ctx).QueryRow(ctx, `SELECT invoice_id = $4 AND amount_minor_units = $5 AND currency_code = $6
		FROM billing.invoice_receipts WHERE tenant_id = $1 AND kind = $2 AND reference = $3`,
		x.TenantID, x.Kind, x.Reference, x.InvoiceID, x.AmountMinorUnits, x.CurrencyCode).Scan(&same)
	if err == nil && !same {
		err = fmt.Errorf("%w: reference %s is already recorded with other details", dom.ErrConflict, x.Reference)
	}
	return false, err
}

// balanceColumns are the due, settled (less what was refunded or reversed) and written-off
// amounts of invoice i.
const balanceColumns = `(i.total_minor_units
	+ COALESCE((SELECT SUM(d.total_debit_minor_units) FROM billing.debit_notes d WHERE d.tenant_id = i.tenant_id AND d.invoice_id = i.invoice_id AND d.status <> 'VOIDED'), 0)
	- COALESCE((SELECT SUM(c.total_credit_minor_units) FROM billing.credit_notes c WHERE c.tenant_id = i.tenant_id AND c.invoice_id = i.invoice_id AND c.status <> 'VOIDED'), 0))::bigint AS due,
	COALESCE((SELECT SUM(CASE s.kind WHEN 'SETTLEMENT' THEN s.amount_minor_units ELSE -s.amount_minor_units END) FROM billing.invoice_receipts s
		WHERE s.tenant_id = i.tenant_id AND s.invoice_id = i.invoice_id AND s.kind IN ('SETTLEMENT','REFUND','REVERSAL')), 0)::bigint AS settled,
	COALESCE((SELECT SUM(CASE w.kind WHEN 'WRITE_OFF' THEN w.amount_minor_units ELSE -w.amount_minor_units END) FROM billing.invoice_receipts w WHERE w.tenant_id = i.tenant_id AND w.invoice_id = i.invoice_id AND w.kind IN ('WRITE_OFF','WRITE_OFF_REVERSAL')), 0)::bigint AS written_off`

func (r *recurringRepository) LockBalance(ctx context.Context, tenantID, invoiceID string) (dom.Balance, error) {
	var b dom.Balance
	// Locked first, in its own statement, so the sums below include whatever a
	// transaction that held the lock has just recorded.
	var id string
	if err := r.q(ctx).QueryRow(ctx, `SELECT invoice_id FROM billing.invoices
		WHERE tenant_id = $1 AND invoice_id = $2 FOR UPDATE`, tenantID, invoiceID).Scan(&id); err != nil {
		return b, found(err)
	}
	return r.Balance(ctx, tenantID, invoiceID)
}

func (r *recurringRepository) Balance(ctx context.Context, tenantID, invoiceID string) (dom.Balance, error) {
	var b dom.Balance
	err := r.q(ctx).QueryRow(ctx, `SELECT `+balanceColumns+`,
			EXISTS (SELECT 1 FROM billing.invoice_receipts r WHERE r.tenant_id = i.tenant_id AND r.invoice_id = i.invoice_id AND r.kind = 'REFUND')
		FROM billing.invoices i WHERE i.tenant_id = $1 AND i.invoice_id = $2`,
		tenantID, invoiceID).Scan(&b.Due, &b.Settled, &b.WrittenOff, &b.Refunded)
	return b, found(err)
}

func (r *recurringRepository) SetPaymentStatus(ctx context.Context, tenantID, invoiceID, status string) error {
	tag, err := r.q(ctx).Exec(ctx, `UPDATE billing.invoices SET payment_status = $3::varchar,
			closed_at = CASE WHEN $3::varchar IN ('PAID','WRITTEN_OFF','CREDITED','REFUNDED') THEN COALESCE(closed_at, NOW()) END,
			version = version + 1, updated_at = NOW()
		WHERE tenant_id = $1 AND invoice_id = $2`, tenantID, invoiceID, status)
	return one(tag, err, dom.ErrNotFound)
}

func (r *recurringRepository) UnpaidBills(ctx context.Context, tenantID, brandID, invoiceID, after string, limit int) ([]dom.UnpaidBill, error) {
	rows, err := r.q(ctx).Query(ctx, `
		SELECT b.invoice_id, b.invoice_number, b.account_id, b.customer_id, b.data_residency_region, b.due, b.settled, b.written_off,
		       b.currency_code, b.issued_at, b.due_date, p.plans
		FROM (SELECT i.invoice_id, i.tenant_id, i.invoice_number, i.account_id, i.customer_id, i.data_residency_region, i.currency_code,
		             GREATEST(COALESCE(i.approved_at, i.issued_at, i.created_at), (SELECT MAX(v.decided_at) FROM billing.payment_reversals v
		               WHERE v.tenant_id = i.tenant_id AND v.invoice_id = i.invoice_id AND v.bill = 'OWED'), (SELECT MAX(w.decided_at) FROM billing.write_offs w
		               WHERE w.tenant_id = i.tenant_id AND w.invoice_id = i.invoice_id AND w.status = 'POSTED' AND w.corrects_write_off_id IS NOT NULL)) AS issued_at, COALESCE(i.due_date, i.issue_date) AS due_date, `+balanceColumns+`
		      FROM billing.invoices i
		      WHERE i.tenant_id = $1 AND i.brand_id = $2 AND i.status = 'ISSUED' AND i.payment_status IN ('UNPAID','PARTLY_PAID')
		        AND i.invoice_id > COALESCE(NULLIF($4, '')::uuid, '00000000-0000-0000-0000-000000000000')
		        AND ($3 = '' OR i.invoice_id = NULLIF($3, '')::uuid)) b
		CROSS JOIN LATERAL (
			SELECT jsonb_agg(DISTINCT jsonb_build_object('subscription_id', s.subscription_id, 'line_reference', s.line_reference,
			         'plan_name', s.plan_name, 'status', s.status,
			         'suspended_for_missed_payment', s.status = 'SUSPENDED' AND starts_with(s.status_reason, $6))) AS plans
			FROM billing.invoice_line_items l
			JOIN billing.subscriptions s ON s.tenant_id = l.tenant_id AND s.subscription_id = l.subscription_id
			WHERE l.tenant_id = b.tenant_id AND l.invoice_id = b.invoice_id AND l.line_kind = 'PLAN') p
		WHERE b.due - b.settled - b.written_off > 0 AND p.plans IS NOT NULL
		ORDER BY b.invoice_id LIMIT $5`, tenantID, brandID, invoiceID, after, limit, dom.MissedReasonPrefix)
	return collect(rows, err, func(row rowScanner) (dom.UnpaidBill, error) {
		var u dom.UnpaidBill
		var b dom.Balance
		var plans []byte
		if err := row.Scan(&u.InvoiceID, &u.InvoiceNumber, &u.AccountID, &u.CustomerID, &u.Region, &b.Due, &b.Settled, &b.WrittenOff,
			&u.CurrencyCode, &u.IssuedAt, &u.DueDate, &plans); err != nil {
			return u, err
		}
		u.Outstanding = b.Outstanding()
		return u, json.Unmarshal(plans, &u.Plans)
	})
}

func (r *recurringRepository) BillHolders(ctx context.Context, tenantID, number string) ([]string, error) {
	rows, err := r.q(ctx).Query(ctx, `SELECT DISTINCT customer_id::text FROM billing.invoices
		WHERE tenant_id = $1::uuid AND upper(invoice_number) = upper($2) LIMIT 50`, tenantID, number)
	if err != nil {
		return nil, fmt.Errorf("bill holders: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (r *recurringRepository) CustomerBills(ctx context.Context, tenantID, customerID string, limit int) ([]dom.CustomerBill, error) {
	rows, err := r.q(ctx).Query(ctx, `
		SELECT b.invoice_id::text, b.invoice_number, b.status, b.payment_status, b.total_minor_units, b.currency_code, b.issued_at, b.due_date,
		       b.created_at, b.due, b.settled, b.written_off
		FROM (SELECT i.*, `+balanceColumns+` FROM billing.invoices i WHERE i.tenant_id = $1::uuid AND i.customer_id = $2::uuid) b
		ORDER BY b.created_at DESC, b.invoice_id LIMIT $3`, tenantID, customerID, limit)
	return collect(rows, err, func(row rowScanner) (dom.CustomerBill, error) {
		var c dom.CustomerBill
		var b dom.Balance
		err := row.Scan(&c.InvoiceID, &c.InvoiceNumber, &c.Status, &c.PaymentStatus, &c.Total, &c.CurrencyCode, &c.IssuedAt, &c.DueDate,
			&c.CreatedAt, &b.Due, &b.Settled, &b.WrittenOff)
		if c.Status == "ISSUED" {
			c.Outstanding = b.Outstanding()
		}
		return c, err
	})
}

func (r *recurringRepository) CustomerPlans(ctx context.Context, tenantID, customerID string, limit int) ([]dom.Subscription, error) {
	rows, err := r.q(ctx).Query(ctx, `SELECT `+subscriptionColumns+` FROM billing.subscriptions
		WHERE tenant_id = $1 AND customer_id = $2 ORDER BY created_at DESC, subscription_id LIMIT $3`, tenantID, customerID, limit)
	return collect(rows, err, scanSubscription)
}
