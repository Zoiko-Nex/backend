package postgres

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	dom "zoikonex/dunning-collections-disputes/internal/domain/missedpayment"
)

type missedPaymentRepository struct{ pool *pgxpool.Pool }

func NewMissedPaymentRepository(pool *pgxpool.Pool) dom.Repository {
	return &missedPaymentRepository{pool: pool}
}

func (r *missedPaymentRepository) q(ctx context.Context) Queryer { return GetQueryer(ctx, r.pool) }

func missing(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return dom.ErrNotFound
	}
	return err
}

func (r *missedPaymentRepository) SaveSettings(ctx context.Context, s *dom.Settings) error {
	return r.q(ctx).QueryRow(ctx, `
		INSERT INTO dunning.missed_payment_settings AS m
			(tenant_id, brand_id, timezone, enabled, starts_on, retry_days, suspend_day, cancel_day, approved_by, reason)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (tenant_id, brand_id) DO UPDATE SET timezone = $3, enabled = $4, starts_on = $5, retry_days = $6,
			suspend_day = $7, cancel_day = $8, approved_by = $9, reason = $10, version = m.version + 1, updated_at = NOW()
		RETURNING version`,
		s.TenantID, s.BrandID, s.Timezone, s.Enabled, s.StartsOn, nonNil(s.RetryDays), s.SuspendDay, s.CancelDay, s.ApprovedBy, s.Reason).Scan(&s.Version)
}

func nonNil(days []int) []int {
	if days == nil {
		return []int{}
	}
	return days
}

const missedSettingsColumns = `tenant_id, brand_id, timezone, enabled, starts_on, retry_days, suspend_day, cancel_day, approved_by, reason, version`

func scanMissedSettings(row pgx.Row) (dom.Settings, error) {
	var s dom.Settings
	return s, row.Scan(&s.TenantID, &s.BrandID, &s.Timezone, &s.Enabled, &s.StartsOn, &s.RetryDays, &s.SuspendDay, &s.CancelDay,
		&s.ApprovedBy, &s.Reason, &s.Version)
}

func (r *missedPaymentRepository) GetSettings(ctx context.Context, tenantID, brandID string) (*dom.Settings, error) {
	s, err := scanMissedSettings(r.q(ctx).QueryRow(ctx, `SELECT `+missedSettingsColumns+`
		FROM dunning.missed_payment_settings WHERE tenant_id = $1 AND brand_id = $2`, tenantID, brandID))
	return &s, missing(err)
}

func (r *missedPaymentRepository) WorkingSettings(ctx context.Context) ([]dom.Settings, error) {
	rows, err := r.q(ctx).Query(ctx, `SELECT `+missedSettingsColumns+`
		FROM dunning.missed_payment_settings s WHERE enabled OR EXISTS (SELECT 1 FROM dunning.missed_payments m
			WHERE m.tenant_id = s.tenant_id AND m.brand_id = s.brand_id AND m.status IN ('OPEN','SUSPENDED'))
		ORDER BY tenant_id, brand_id`)
	return gather(rows, err, scanMissedSettings)
}

func gather[T any](rows pgx.Rows, err error, scan func(pgx.Row) (T, error)) ([]T, error) {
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

func (r *missedPaymentRepository) AddCase(ctx context.Context, c *dom.Case) (bool, error) {
	plans, err := json.Marshal(c.Plans)
	if err != nil {
		return false, err
	}
	err = r.q(ctx).QueryRow(ctx, `
		INSERT INTO dunning.missed_payments (tenant_id, brand_id, data_residency_region, invoice_id, invoice_number, account_id,
			customer_id, outstanding_minor_units, currency_code, plans, day_zero, retry_days, suspend_day, cancel_day)
		SELECT $1::uuid, $2::uuid, $3::varchar, $4::uuid, $5::varchar, $6::uuid, $7::uuid, $8::bigint, $9::char(3), $10::jsonb,
		       $11::date, $12::int[], $13::int, $14::int
		WHERE NOT EXISTS (SELECT 1 FROM dunning.cases k WHERE k.tenant_id = $1::uuid AND k.invoice_id = $4::uuid
			AND k.status NOT IN ('RESOLVED','WRITTEN_OFF'))
		ON CONFLICT (tenant_id, invoice_id) DO NOTHING RETURNING missed_payment_id`,
		c.TenantID, c.BrandID, c.Region, c.InvoiceID, c.InvoiceNumber, c.AccountID, c.CustomerID, c.Outstanding, c.CurrencyCode,
		string(plans), c.DayZero, nonNil(c.RetryDays), c.SuspendDay, c.CancelDay).Scan(&c.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

const missedColumns = `missed_payment_id, tenant_id, brand_id, data_residency_region, invoice_id, invoice_number, account_id, customer_id,
	outstanding_minor_units, currency_code, plans, day_zero, retry_days, suspend_day, cancel_day, status, hold, suspended_on, paid_at,
	closed_at, version`

func scanMissed(row pgx.Row) (dom.Case, error) {
	var c dom.Case
	var plans []byte
	if err := row.Scan(&c.ID, &c.TenantID, &c.BrandID, &c.Region, &c.InvoiceID, &c.InvoiceNumber, &c.AccountID, &c.CustomerID,
		&c.Outstanding, &c.CurrencyCode, &plans, &c.DayZero, &c.RetryDays, &c.SuspendDay, &c.CancelDay, &c.Status, &c.Hold,
		&c.SuspendedOn, &c.PaidAt, &c.ClosedAt, &c.Version); err != nil {
		return c, err
	}
	return c, json.Unmarshal(plans, &c.Plans)
}

func (r *missedPaymentRepository) Live(ctx context.Context, tenantID, brandID string) ([]dom.Case, error) {
	rows, err := r.q(ctx).Query(ctx, `SELECT `+missedColumns+` FROM dunning.missed_payments
		WHERE tenant_id = $1 AND brand_id = $2 AND status IN ('OPEN','SUSPENDED') ORDER BY day_zero, missed_payment_id`, tenantID, brandID)
	return gather(rows, err, scanMissed)
}

// List shows the oldest bills first, with their steps.
func (r *missedPaymentRepository) List(ctx context.Context, tenantID, brandID, status string, limit, offset int) ([]dom.Case, error) {
	rows, err := r.q(ctx).Query(ctx, `SELECT `+missedColumns+` FROM dunning.missed_payments
		WHERE tenant_id = $1 AND ($2 = '' OR brand_id::text = $2) AND ($3 = '' OR status = $3)
		ORDER BY day_zero, missed_payment_id LIMIT $4 OFFSET $5`, tenantID, brandID, status, limit, offset)
	cases, err := gather(rows, err, scanMissed)
	if err != nil || len(cases) == 0 {
		return cases, err
	}
	ids, at := make([]string, len(cases)), map[string]int{}
	for i, c := range cases {
		ids[i], at[c.ID] = c.ID, i
	}
	steps, err := r.steps(ctx, tenantID, ids)
	for _, s := range steps {
		c := &cases[at[s.CaseID]]
		c.Steps = append(c.Steps, s)
	}
	return cases, err
}

func (r *missedPaymentRepository) Lock(ctx context.Context, tenantID, id string) (*dom.Case, error) {
	c, err := scanMissed(r.q(ctx).QueryRow(ctx, `SELECT `+missedColumns+` FROM dunning.missed_payments
		WHERE tenant_id = $1 AND missed_payment_id = $2 FOR UPDATE`, tenantID, id))
	if err != nil {
		return nil, missing(err)
	}
	c.Steps, err = r.steps(ctx, tenantID, []string{id})
	return &c, err
}

func (r *missedPaymentRepository) SaveCase(ctx context.Context, c *dom.Case) error {
	plans, err := json.Marshal(c.Plans)
	if err != nil {
		return err
	}
	tag, err := r.q(ctx).Exec(ctx, `UPDATE dunning.missed_payments SET outstanding_minor_units = $3, status = $4, hold = $5,
			suspended_on = $6, paid_at = $7, closed_at = $8, day_zero = $9, plans = $10::jsonb, version = version + 1, updated_at = NOW()
		WHERE tenant_id = $1 AND missed_payment_id = $2`,
		c.TenantID, c.ID, c.Outstanding, c.Status, c.Hold, c.SuspendedOn, c.PaidAt, c.ClosedAt,
		c.DayZero, string(plans))
	if err == nil && tag.RowsAffected() == 0 {
		return dom.ErrNotFound
	}
	c.Version++
	return err
}

const stepColumns = `step_id, tenant_id, missed_payment_id, kind, day, due_on, status, note, carrier_reference, started_by, started_at,
	done_by, done_at, evidence_id`

func scanStep(row pgx.Row) (dom.Step, error) {
	var s dom.Step
	return s, row.Scan(&s.ID, &s.TenantID, &s.CaseID, &s.Kind, &s.Day, &s.DueOn, &s.Status, &s.Note, &s.CarrierReference,
		&s.StartedBy, &s.StartedAt, &s.DoneBy, &s.DoneAt, &s.EvidenceID)
}

func (r *missedPaymentRepository) steps(ctx context.Context, tenantID string, cases []string) ([]dom.Step, error) {
	rows, err := r.q(ctx).Query(ctx, `SELECT `+stepColumns+` FROM dunning.missed_payment_steps
		WHERE tenant_id = $1 AND missed_payment_id = ANY($2::uuid[]) ORDER BY due_on, day, created_at`, tenantID, cases)
	return gather(rows, err, scanStep)
}

func (r *missedPaymentRepository) PutStep(ctx context.Context, s dom.Step) error {
	_, err := r.q(ctx).Exec(ctx, `
		INSERT INTO dunning.missed_payment_steps AS m (tenant_id, missed_payment_id, kind, day, due_on, status, note)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (missed_payment_id, kind, day) DO UPDATE SET due_on = $5, status = $6, note = $7, updated_at = NOW()
		WHERE m.status = 'DROPPED'`, s.TenantID, s.CaseID, s.Kind, s.Day, s.DueOn, s.Status, s.Note)
	return err
}

func (r *missedPaymentRepository) SaveStep(ctx context.Context, s *dom.Step) error {
	_, err := r.q(ctx).Exec(ctx, `UPDATE dunning.missed_payment_steps SET status = $3, note = $4, carrier_reference = $5,
			started_by = $6, started_at = $7, done_by = $8, done_at = $9, evidence_id = $10, updated_at = NOW()
		WHERE tenant_id = $1 AND step_id = $2`,
		s.TenantID, s.ID, s.Status, s.Note, s.CarrierReference, s.StartedBy, s.StartedAt, s.DoneBy, s.DoneAt, s.EvidenceID)
	return err
}

func (r *missedPaymentRepository) GetStep(ctx context.Context, tenantID, stepID string) (*dom.Step, error) {
	s, err := scanStep(r.q(ctx).QueryRow(ctx, `SELECT `+stepColumns+` FROM dunning.missed_payment_steps
		WHERE tenant_id = $1 AND step_id = $2`, tenantID, stepID))
	return &s, missing(err)
}

func (r *missedPaymentRepository) InDispute(ctx context.Context, tenantID, invoiceID string) (bool, error) {
	var open bool
	err := r.q(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM dunning.disputes
		WHERE tenant_id = $1 AND invoice_id = $2 AND status IN ('OPEN','INVESTIGATING'))`, tenantID, invoiceID).Scan(&open)
	return open, err
}
