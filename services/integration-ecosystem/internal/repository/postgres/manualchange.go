package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	"zoikonex/integration-ecosystem/internal/domain/manualchange"
)

type manualChangeRepository struct{ pool *pgxpool.Pool }

// NewManualChangeRepository stores manual provider-portal changes (000037).
func NewManualChangeRepository(pool *pgxpool.Pool) manualchange.Repository {
	return &manualChangeRepository{pool: pool}
}

func keyParts(k *guardrail.SubscriberKey) (any, any) {
	if k == nil {
		return nil, nil
	}
	return k.HMAC, k.Last4
}

func (r *manualChangeRepository) Create(ctx context.Context, c *manualchange.Change) error {
	mh, ml := keyParts(c.MSISDN)
	ih, il := keyParts(c.ICCID)
	err := GetQueryer(ctx, r.pool).QueryRow(ctx, `INSERT INTO integration.manual_provider_changes
		(tenant_id, brand_id, connector_id, msisdn_hmac, msisdn_last4, iccid_hmac, iccid_last4, operation,
		 incident_reference, reason, performed_by, performed_at, created_by, updated_by, source_system)
		VALUES ($1::uuid, COALESCE(NULLIF($2,'')::uuid, '00000000-0000-0000-0000-000000000000'::uuid), $3::uuid,
		        $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $13, 'MANUAL_PORTAL')
		RETURNING change_id::text, status, version, created_at`,
		c.TenantID, c.BrandID, c.ConnectorID, mh, ml, ih, il, c.Operation, c.IncidentReference, c.Reason,
		c.PerformedBy, c.PerformedAt, c.CreatedBy).Scan(&c.ChangeID, &c.Status, &c.Version, &c.CreatedAt)
	if err != nil {
		return fmt.Errorf("record manual change: %w", err)
	}
	return nil
}

const manualChangeColumns = `change_id::text, tenant_id::text, brand_id::text, connector_id::text,
	msisdn_hmac, COALESCE(msisdn_last4,''), iccid_hmac, COALESCE(iccid_last4,''), operation, incident_reference,
	reason, performed_by, performed_at, status, reconciled_at, COALESCE(reconciled_by,''), COALESCE(carrier_state,''),
	COALESCE(carrier_plan_reference,''), COALESCE(reconcile_invocation_id::text,''), version, created_at, created_by`

func scanManualChange(row pgx.Row) (*manualchange.Change, error) {
	var c manualchange.Change
	var mh, ih *string
	err := row.Scan(&c.ChangeID, &c.TenantID, &c.BrandID, &c.ConnectorID, &mh, &c.MSISDNLast4, &ih, &c.ICCIDLast4,
		&c.Operation, &c.IncidentReference, &c.Reason, &c.PerformedBy, &c.PerformedAt, &c.Status, &c.ReconciledAt,
		&c.ReconciledBy, &c.CarrierState, &c.CarrierPlanReference, &c.ReconcileInvocationID, &c.Version, &c.CreatedAt, &c.CreatedBy)
	if err != nil {
		return nil, err
	}
	if mh != nil {
		c.MSISDN = &guardrail.SubscriberKey{Type: guardrail.IdentifierMSISDN, HMAC: *mh, Last4: c.MSISDNLast4}
	}
	if ih != nil {
		c.ICCID = &guardrail.SubscriberKey{Type: guardrail.IdentifierICCID, HMAC: *ih, Last4: c.ICCIDLast4}
	}
	return &c, nil
}

func (r *manualChangeRepository) Get(ctx context.Context, tenantID, changeID string) (*manualchange.Change, error) {
	c, err := scanManualChange(GetQueryer(ctx, r.pool).QueryRow(ctx, `SELECT `+manualChangeColumns+`
		FROM integration.manual_provider_changes
		WHERE tenant_id = $1::uuid AND change_id = $2::uuid AND deleted_at IS NULL`, tenantID, changeID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get manual change: %w", err)
	}
	return c, nil
}

func (r *manualChangeRepository) List(ctx context.Context, tenantID, status string, limit int) ([]manualchange.Change, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `SELECT `+manualChangeColumns+`
		FROM integration.manual_provider_changes
		WHERE tenant_id = $1::uuid AND ($2 = '' OR status = $2) AND deleted_at IS NULL
		ORDER BY created_at DESC LIMIT $3`, tenantID, status, limit)
	if err != nil {
		return nil, fmt.Errorf("list manual changes: %w", err)
	}
	defer rows.Close()
	out := []manualchange.Change{}
	for rows.Next() {
		c, err := scanManualChange(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

func (r *manualChangeRepository) Reconcile(ctx context.Context, c *manualchange.Change) error {
	tag, err := GetQueryer(ctx, r.pool).Exec(ctx, `UPDATE integration.manual_provider_changes
		SET status = 'RECONCILED', reconciled_at = $3, reconciled_by = $4, carrier_state = $5,
		    carrier_plan_reference = NULLIF($6,''), reconcile_invocation_id = NULLIF($7,'')::uuid,
		    updated_at = NOW(), updated_by = $4, version = version + 1
		WHERE tenant_id = $1::uuid AND change_id = $2::uuid AND status = 'OPEN'`,
		c.TenantID, c.ChangeID, c.ReconciledAt, c.ReconciledBy, c.CarrierState, c.CarrierPlanReference, c.ReconcileInvocationID)
	if err != nil {
		return fmt.Errorf("reconcile manual change: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return manualchange.ErrNotOpen
	}
	return nil
}

// OpenOnLine is asked before an automated write, for the context's tenant.
func (r *manualChangeRepository) OpenOnLine(ctx context.Context, connectorID string, keys []guardrail.SubscriberKey) (bool, error) {
	var hmacs []string
	for _, k := range keys {
		hmacs = append(hmacs, k.HMAC)
	}
	if len(hmacs) == 0 {
		return false, nil
	}
	var open bool
	err := GetQueryer(ctx, r.pool).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM integration.manual_provider_changes
		WHERE tenant_id = $3::uuid AND connector_id = $1::uuid AND status = 'OPEN' AND deleted_at IS NULL
		  AND (msisdn_hmac = ANY($2) OR iccid_hmac = ANY($2)))`, connectorID, hmacs, GetTenantID(ctx)).Scan(&open)
	if err != nil {
		return false, fmt.Errorf("check open manual changes: %w", err)
	}
	return open, nil
}
