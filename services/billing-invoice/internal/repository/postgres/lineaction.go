package postgres

import (
	"context"
	"fmt"

	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

func (r *recurringRepository) LineActionSeen(ctx context.Context, a dom.LineAction) (known, overtaken bool, err error) {
	err = r.q(ctx).QueryRow(ctx, `
		SELECT COALESCE(bool_or(line_action_id = $3), FALSE),
		       COALESCE(bool_or(finished_at > $4 AND (kind = 'CHANGE_PLAN') = ($5 = 'CHANGE_PLAN')), FALSE)
		  FROM billing.line_actions_applied WHERE tenant_id = $1 AND subscription_id = $2`,
		a.TenantID, a.SubscriptionID, a.ID, a.FinishedAt, a.Kind).Scan(&known, &overtaken)
	if err != nil {
		return false, false, fmt.Errorf("read applied line actions: %w", err)
	}
	return known, overtaken, nil
}

func (r *recurringRepository) SaveLineAction(ctx context.Context, a dom.LineAction, region, jurisdiction string, applied bool) error {
	status := "NOTHING_TO_DO"
	if applied {
		status = "APPLIED"
	}
	_, err := r.q(ctx).Exec(ctx, `
		INSERT INTO billing.line_actions_applied (line_action_id, tenant_id, brand_id, subscription_id, kind, finished_at, status,
			data_residency_region, jurisdiction_code, created_by, updated_by, correlation_id, evidence_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $10, $11, $12)`,
		a.ID, a.TenantID, a.BrandID, a.SubscriptionID, a.Kind, a.FinishedAt, status, region, jurisdiction, a.Actor, a.CorrelationID, a.EvidenceID)
	if err != nil {
		return fmt.Errorf("record the applied line action: %w", err)
	}
	return nil
}
