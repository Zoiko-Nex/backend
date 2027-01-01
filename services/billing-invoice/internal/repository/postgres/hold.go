package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

// internalBill is true for a bill (named by its alias) that charges an internal line.
func internalBill(bill string) string {
	return `EXISTS (SELECT 1 FROM billing.invoice_line_items li JOIN billing.subscriptions sub ON sub.tenant_id = li.tenant_id AND sub.subscription_id = li.subscription_id
		WHERE li.tenant_id = ` + bill + `.tenant_id AND li.invoice_id = ` + bill + `.invoice_id AND sub.internal)`
}

func (r *recurringRepository) LockLine(ctx context.Context, tenantID, line string) (internal bool, err error) {
	if _, err := r.q(ctx).Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('billing.line:' || $1::text || ':' || $2::text, 0))`, tenantID, line); err != nil {
		return false, fmt.Errorf("lock the line: %w", err)
	}
	err = r.q(ctx).QueryRow(ctx, `SELECT internal FROM billing.internal_lines WHERE tenant_id = $1 AND line_reference = $2`, tenantID, line).Scan(&internal)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return internal, err
}

func (r *recurringRepository) SaveInternalLine(ctx context.Context, l dom.InternalLine) (bool, error) {
	tag, err := r.q(ctx).Exec(ctx, `
		INSERT INTO billing.internal_lines AS i (tenant_id, line_reference, brand_id, internal, changed_at, created_by, updated_by, correlation_id)
		VALUES ($1, $2, $3, $4, $5, $6, $6, $7)
		ON CONFLICT (tenant_id, line_reference) DO UPDATE SET internal = EXCLUDED.internal, changed_at = EXCLUDED.changed_at, brand_id = EXCLUDED.brand_id,
			updated_by = EXCLUDED.updated_by, updated_at = NOW(), correlation_id = EXCLUDED.correlation_id, version = i.version + 1
		WHERE i.changed_at < EXCLUDED.changed_at`, l.TenantID, l.LineReference, l.BrandID, l.Internal, l.ChangedAt, l.Actor, l.CorrelationID)
	if err != nil {
		return false, fmt.Errorf("record the internal line: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

func (r *recurringRepository) LivePlanOfLine(ctx context.Context, tenantID, line string) (*dom.Subscription, bool, error) {
	s, err := scanSubscription(r.q(ctx).QueryRow(ctx, `SELECT `+subscriptionColumns+` FROM billing.subscriptions
		WHERE tenant_id = $1 AND line_reference = $2 AND status <> 'CANCELLED' FOR UPDATE`, tenantID, line))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read the line's plan: %w", err)
	}
	var billed bool
	err = r.q(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM billing.billed_periods WHERE tenant_id = $1 AND subscription_id = $2)`, tenantID, s.ID).Scan(&billed)
	return &s, billed, err
}

func (r *recurringRepository) HeldPlans(ctx context.Context, tenantID, brandID string) ([]dom.Subscription, error) {
	rows, err := r.q(ctx).Query(ctx, `SELECT `+subscriptionColumns+` FROM billing.subscriptions
		WHERE tenant_id = $1 AND brand_id = $2 AND billing_hold AND status = 'ACTIVE' ORDER BY plan_name, account_id, subscription_id`, tenantID, brandID)
	return collect(rows, err, scanSubscription)
}
