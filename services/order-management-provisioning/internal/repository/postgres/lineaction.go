package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/order-management-provisioning/internal/domain/lineaction"
)

type lineActionRepository struct{ pool *pgxpool.Pool }

// NewLineActionRepository keeps changes to lines in service (migration 000015).
func NewLineActionRepository(pool *pgxpool.Pool) lineaction.Repository {
	return &lineActionRepository{pool: pool}
}

func (r *lineActionRepository) Line(ctx context.Context, tenantID, customerID, simID string, lock bool) (*lineaction.Line, error) {
	q := GetQueryer(ctx, r.pool)
	if lock {
		if _, err := q.Exec(ctx, `SELECT 1 FROM ordering.sim_records WHERE tenant_id = $1::uuid AND sim_id = $2::uuid FOR UPDATE`, tenantID, simID); err != nil {
			return nil, fmt.Errorf("lock line: %w", err)
		}
	}
	var l lineaction.Line
	err := q.QueryRow(ctx, `
		WITH RECURSIVE line AS (
			SELECT * FROM ordering.sim_records
			 WHERE tenant_id = $1::uuid AND assigned_customer_id = $2::uuid AND sim_id = $3::uuid AND deleted_at IS NULL
		), had AS (  -- the line's SIM and, through finished SIM changes, those before it
			SELECT sim_id FROM line
			UNION
			SELECT a.sim_id FROM ordering.line_actions a JOIN had ON a.new_sim_id = had.sim_id
			 WHERE a.tenant_id = $1::uuid AND a.status = 'DONE'
		)
		SELECT l.sim_id::text, l.tenant_id::text, l.brand_id::text, l.assigned_customer_id::text,
		       COALESCE(l.assigned_account_id::text, ''), COALESCE(l.assigned_subscriber_id::text, ''),
		       COALESCE(l.order_id::text, ''), COALESCE(l.provisioning_id::text, ''),
		       l.msisdn, l.iccid, l.sim_type, l.status, COALESCE(a.product_id::text, d.product_id::text, ''), COALESCE(a.plan_reference, d.plan_reference, ''),
		       l.jurisdiction_code, l.data_residency_region,
		       array_remove(ARRAY[a.activation_id::text, l.provisioning_id::text, NULLIF(l.msisdn, ''),
		           CASE WHEN l.msisdn ~ '^[0-9]{10}$' THEN '1' || l.msisdn WHEN l.msisdn ~ '^1[0-9]{10}$' THEN substr(l.msisdn, 2) END]
		         || (SELECT array_agg(s.sim_id::text) || array_agg(s.iccid) FROM ordering.sim_records s JOIN had USING (sim_id)
		              WHERE s.tenant_id = $1::uuid)
		         || (SELECT array_agg(n.msisdn) FROM ordering.line_actions n JOIN had USING (sim_id)  -- numbers it had before
		              WHERE n.tenant_id = $1::uuid AND n.kind = 'CHANGE_NUMBER' AND n.status = 'DONE'), NULL),
		       COALESCE((SELECT o.line_action_id::text FROM ordering.line_actions o
		                  WHERE o.tenant_id = $1::uuid AND o.sim_id = l.sim_id AND o.status IN ('REQUESTED','SENT','NEEDS_ATTENTION')), '')
		  FROM line l
		  LEFT JOIN ordering.order_activations a ON a.tenant_id = l.tenant_id AND a.sim_id = l.sim_id AND a.status = 'ACTIVE'
		  LEFT JOIN ordering.adopted_lines d ON d.tenant_id = l.tenant_id AND d.sim_id = l.sim_id AND d.status = 'ACTIVE'`,
		tenantID, customerID, simID).Scan(&l.SIMID, &l.TenantID, &l.BrandID, &l.CustomerID, &l.AccountID, &l.SubscriberID,
		&l.OrderID, &l.ProvisioningID, &l.MSISDN, &l.ICCID, &l.SIMType, &l.Status, &l.ProductID, &l.PlanReference,
		&l.Jurisdiction, &l.Region, &l.References, &l.OpenAction)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, lineaction.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read line: %w", err)
	}
	return &l, nil
}

const lineActionColumns = `line_action_id::text, tenant_id::text, brand_id::text, request_key, customer_id::text, sim_id::text, kind, reason,
	msisdn, iccid, COALESCE(new_sim_id::text, ''), new_iccid, COALESCE(product_id::text, ''), COALESCE(price_rule_id::text, ''), plan_name,
	plan_reference, postal_code, new_msisdn, COALESCE(subscription_id::text, ''), check_id::text, check_method, status, provider_status, provider_reference,
	confirmed_by, note, checks, next_check_at, deadline_at, sent_at, finished_at, jurisdiction_code, data_residency_region, version,
	correlation_id, evidence_id, created_by, created_at, updated_by`

func scanLineAction(row pgx.CollectableRow) (lineaction.Action, error) {
	var a lineaction.Action
	err := row.Scan(&a.ID, &a.TenantID, &a.BrandID, &a.RequestKey, &a.CustomerID, &a.SIMID, &a.Kind, &a.Reason,
		&a.MSISDN, &a.ICCID, &a.NewSIMID, &a.NewICCID, &a.ProductID, &a.PriceRuleID, &a.PlanName,
		&a.PlanReference, &a.PostalCode, &a.NewMSISDN, &a.SubscriptionID, &a.CheckID, &a.CheckMethod, &a.Status, &a.ProviderStatus, &a.ProviderRef,
		&a.ConfirmedBy, &a.Note, &a.Checks, &a.NextCheckAt, &a.DeadlineAt, &a.SentAt, &a.FinishedAt, &a.Jurisdiction, &a.Region, &a.Version,
		&a.CorrelationID, &a.EvidenceID, &a.CreatedBy, &a.CreatedAt, &a.UpdatedBy)
	return a, err
}

func (r *lineActionRepository) query(ctx context.Context, sql string, args ...any) ([]lineaction.Action, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("read line actions: %w", err)
	}
	return pgx.CollectRows(rows, scanLineAction)
}

func (r *lineActionRepository) Create(ctx context.Context, a *lineaction.Action) error {
	err := GetQueryer(ctx, r.pool).QueryRow(ctx, `
		INSERT INTO ordering.line_actions (line_action_id, tenant_id, brand_id, request_key, customer_id, sim_id, kind, reason,
			msisdn, iccid, new_sim_id, new_iccid, product_id, price_rule_id, plan_name, plan_reference, subscription_id,
			check_id, check_method, status, next_check_at, deadline_at, jurisdiction_code, data_residency_region,
			correlation_id, evidence_id, created_by, updated_by, postal_code)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5::uuid, $6::uuid, $7, $8, $9, $10, NULLIF($11, '')::uuid, $12,
			NULLIF($13, '')::uuid, NULLIF($14, '')::uuid, $15, $16, NULLIF($17, '')::uuid, $18::uuid, $19, $20, $21, $22, $23, $24,
			$25, $26, $27, $27, $28)
		RETURNING version, created_at`,
		a.ID, a.TenantID, a.BrandID, a.RequestKey, a.CustomerID, a.SIMID, a.Kind, a.Reason, a.MSISDN, a.ICCID, a.NewSIMID, a.NewICCID,
		a.ProductID, a.PriceRuleID, a.PlanName, a.PlanReference, a.SubscriptionID, a.CheckID, a.CheckMethod, a.Status, a.NextCheckAt,
		a.DeadlineAt, a.Jurisdiction, a.Region, a.CorrelationID, a.EvidenceID, a.CreatedBy, a.PostalCode).Scan(&a.Version, &a.CreatedAt)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return lineaction.ErrOpenAction
	}
	if err != nil {
		return fmt.Errorf("create line action: %w", err)
	}
	return nil
}

func (r *lineActionRepository) ByRequestKey(ctx context.Context, tenantID, key string) (*lineaction.Action, error) {
	list, err := r.query(ctx, `SELECT `+lineActionColumns+` FROM ordering.line_actions WHERE tenant_id = $1::uuid AND request_key = $2`, tenantID, key)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}

func (r *lineActionRepository) Get(ctx context.Context, tenantID, id string, lock bool) (*lineaction.Action, error) {
	sql := `SELECT ` + lineActionColumns + ` FROM ordering.line_actions WHERE tenant_id = $1::uuid AND line_action_id = $2::uuid`
	if lock {
		sql += ` FOR UPDATE`
	}
	list, err := r.query(ctx, sql, tenantID, id)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, lineaction.ErrNotFound
	}
	return &list[0], nil
}

func (r *lineActionRepository) ListByCustomer(ctx context.Context, tenantID, customerID string, limit int) ([]lineaction.Action, error) {
	return r.query(ctx, `SELECT `+lineActionColumns+` FROM ordering.line_actions
		WHERE tenant_id = $1::uuid AND customer_id = $2::uuid ORDER BY created_at DESC, line_action_id LIMIT $3`, tenantID, customerID, limit)
}

func (r *lineActionRepository) Update(ctx context.Context, a *lineaction.Action) error {
	err := GetQueryer(ctx, r.pool).QueryRow(ctx, `
		UPDATE ordering.line_actions SET status = $3, provider_status = $4, provider_reference = $5, confirmed_by = $6, note = $7,
			checks = $8, next_check_at = $9, sent_at = $10, finished_at = $11, evidence_id = $12, updated_by = $13, new_msisdn = $15,
			updated_at = NOW(), version = version + 1
		 WHERE tenant_id = $1::uuid AND line_action_id = $2::uuid AND version = $14
		RETURNING version`,
		a.TenantID, a.ID, a.Status, a.ProviderStatus, a.ProviderRef, a.ConfirmedBy, a.Note, a.Checks, a.NextCheckAt, a.SentAt,
		a.FinishedAt, a.EvidenceID, a.UpdatedBy, a.Version, a.NewMSISDN).Scan(&a.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		return lineaction.ErrStaleVersion
	}
	if err != nil {
		return fmt.Errorf("update line action: %w", err)
	}
	return nil
}

func (r *lineActionRepository) ClaimDue(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]lineaction.Action, error) {
	return r.query(ctx, `
		UPDATE ordering.line_actions SET next_check_at = $1 + make_interval(secs => $2)
		 WHERE line_action_id IN (SELECT line_action_id FROM ordering.line_actions
		        WHERE status IN ('REQUESTED','SENT','NEEDS_ATTENTION') AND next_check_at <= $1
		        ORDER BY next_check_at LIMIT $3 FOR UPDATE SKIP LOCKED)
		RETURNING `+lineActionColumns, now, lease.Seconds(), limit)
}

func (r *lineActionRepository) MoveActivation(ctx context.Context, tenantID, simID, newSIMID, actor string) error {
	return r.activation(ctx, `sim_id = $4::uuid`, tenantID, simID, actor, newSIMID)
}

func (r *lineActionRepository) SetPlan(ctx context.Context, tenantID, simID, productID, planReference, actor string) error {
	return r.activation(ctx, `product_id = $4::uuid, plan_reference = $5`, tenantID, simID, actor, productID, planReference)
}

func (r *lineActionRepository) SetNumber(ctx context.Context, tenantID, simID, msisdn, actor string) error {
	// An adopted line has no number of its own: it is read from the SIM.
	_, err := GetQueryer(ctx, r.pool).Exec(ctx, `UPDATE ordering.order_activations SET msisdn = $4, updated_by = $3, updated_at = NOW(),
		version = version + 1 WHERE tenant_id = $1::uuid AND sim_id = $2::uuid AND status = 'ACTIVE'`, tenantID, simID, actor, msisdn)
	if err != nil {
		return fmt.Errorf("update the number of the line's activation: %w", err)
	}
	return nil
}

// activation changes the line's activation, or its adopted line (000016) when
// it was live before ZoikoNex.
func (r *lineActionRepository) activation(ctx context.Context, set, tenantID, simID, actor string, args ...any) error {
	for _, table := range []string{"ordering.order_activations", "ordering.adopted_lines"} {
		_, err := GetQueryer(ctx, r.pool).Exec(ctx, `UPDATE `+table+` SET `+set+`, updated_by = $3, updated_at = NOW(), version = version + 1
			WHERE tenant_id = $1::uuid AND sim_id = $2::uuid AND status = 'ACTIVE'`, append([]any{tenantID, simID, actor}, args...)...)
		if err != nil {
			return fmt.Errorf("update the line's activation: %w", err)
		}
	}
	return nil
}
