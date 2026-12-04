package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/order-management-provisioning/internal/domain/manualtask"
)

type manualTaskRepository struct {
	pool *pgxpool.Pool
}

func NewManualTaskRepository(pool *pgxpool.Pool) manualtask.Repository {
	return &manualTaskRepository{pool: pool}
}

const manualTaskColumns = `
		task_id, tenant_id, brand_id, order_id, provisioning_id,
		supplier_code, task_type, status,
		COALESCE(assigned_to,''), claimed_at,
		COALESCE(resolved_by,''), resolved_at, resolution_reason,
		provider_reference, network_identity, operator_notes,
		evidence_id, evidence_event_id,
		country_code, jurisdiction_code, data_residency_region, version,
		created_at, COALESCE(created_by,''), updated_at, COALESCE(updated_by,''),
		correlation_id, causation_id, trace_id, COALESCE(source_system,'')`

func scanManualTask(row pgx.Row) (*manualtask.Task, error) {
	var t manualtask.Task
	err := row.Scan(
		&t.TaskID, &t.TenantID, &t.BrandID, &t.OrderID, &t.ProvisioningID,
		&t.SupplierCode, &t.TaskType, &t.Status,
		&t.AssignedTo, &t.ClaimedAt,
		&t.ResolvedBy, &t.ResolvedAt, &t.ResolutionReason,
		&t.ProviderReference, &t.NetworkIdentity, &t.OperatorNotes,
		&t.EvidenceID, &t.EvidenceEventID,
		&t.CountryCode, &t.JurisdictionCode, &t.DataResidencyRegion, &t.Version,
		&t.CreatedAt, &t.CreatedBy, &t.UpdatedAt, &t.UpdatedBy,
		&t.CorrelationID, &t.CausationID, &t.TraceID, &t.SourceSystem,
	)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func (r *manualTaskRepository) Create(ctx context.Context, t *manualtask.Task) error {
	db := GetQueryer(ctx, r.pool)
	err := db.QueryRow(ctx, `
		INSERT INTO ordering.manual_fulfilment_tasks (
			task_id, tenant_id, brand_id, order_id, provisioning_id,
			supplier_code, task_type, status,
			country_code, jurisdiction_code, data_residency_region, version,
			created_at, created_by, updated_at, updated_by,
			correlation_id, causation_id, trace_id, source_system
		) VALUES (
			COALESCE(NULLIF($1,'')::uuid, gen_random_uuid()), $2::uuid, $3::uuid, $4::uuid, $5::uuid,
			$6, $7, $8,
			$9, $10, $11, $12,
			$13, NULLIF($14,''), $15, NULLIF($16,''),
			$17, $18, $19, NULLIF($20,'')
		) RETURNING task_id
	`,
		t.TaskID, t.TenantID, t.BrandID, t.OrderID, t.ProvisioningID,
		t.SupplierCode, t.TaskType, t.Status,
		t.CountryCode, t.JurisdictionCode, t.DataResidencyRegion, t.Version,
		t.CreatedAt, t.CreatedBy, t.UpdatedAt, t.UpdatedBy,
		t.CorrelationID, t.CausationID, t.TraceID, t.SourceSystem,
	).Scan(&t.TaskID)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "uq_manual_task_open_per_provisioning" {
			return manualtask.ErrOpenTaskExists
		}
		return fmt.Errorf("manual task create: %w", err)
	}
	return nil
}

func (r *manualTaskRepository) GetByID(ctx context.Context, tenantID, taskID string) (*manualtask.Task, error) {
	return r.getOne(ctx, tenantID, taskID, "")
}

func (r *manualTaskRepository) GetByIDForUpdate(ctx context.Context, tenantID, taskID string) (*manualtask.Task, error) {
	if _, ok := txFromContext(ctx); !ok {
		return nil, errors.New("manual task GetByIDForUpdate requires a transaction")
	}
	return r.getOne(ctx, tenantID, taskID, " FOR UPDATE")
}

func (r *manualTaskRepository) getOne(ctx context.Context, tenantID, taskID, lock string) (*manualtask.Task, error) {
	db := GetQueryer(ctx, r.pool)
	t, err := scanManualTask(db.QueryRow(ctx, `
		SELECT `+manualTaskColumns+`
		FROM ordering.manual_fulfilment_tasks
		WHERE task_id=$1::uuid AND tenant_id=$2::uuid AND deleted_at IS NULL`+lock, taskID, tenantID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("manual task get: %w", err)
	}
	return t, nil
}

func (r *manualTaskRepository) ListOpenByOrderForUpdate(ctx context.Context, tenantID, orderID string) ([]*manualtask.Task, error) {
	if _, ok := txFromContext(ctx); !ok {
		return nil, errors.New("manual task ListOpenByOrderForUpdate requires a transaction")
	}
	return r.query(ctx, `
		SELECT `+manualTaskColumns+`
		FROM ordering.manual_fulfilment_tasks
		WHERE tenant_id=$1::uuid AND order_id=$2::uuid
		  AND status IN ('OPEN','CLAIMED') AND deleted_at IS NULL
		ORDER BY created_at, task_id
		FOR UPDATE
	`, tenantID, orderID)
}

func (r *manualTaskRepository) ListOpenByProvisioningForUpdate(ctx context.Context, tenantID, provisioningID string) ([]*manualtask.Task, error) {
	if _, ok := txFromContext(ctx); !ok {
		return nil, errors.New("manual task ListOpenByProvisioningForUpdate requires a transaction")
	}
	return r.query(ctx, `
		SELECT `+manualTaskColumns+`
		FROM ordering.manual_fulfilment_tasks
		WHERE tenant_id=$1::uuid AND provisioning_id=$2::uuid
		  AND status IN ('OPEN','CLAIMED') AND deleted_at IS NULL
		ORDER BY created_at, task_id
		FOR UPDATE
	`, tenantID, provisioningID)
}

func (r *manualTaskRepository) ListByOrder(ctx context.Context, tenantID, orderID string) ([]*manualtask.Task, error) {
	return r.query(ctx, `
		SELECT `+manualTaskColumns+`
		FROM ordering.manual_fulfilment_tasks
		WHERE tenant_id=$1::uuid AND order_id=$2::uuid AND deleted_at IS NULL
		ORDER BY created_at, task_id
	`, tenantID, orderID)
}

// List returns the queue, oldest first. Optional filters are appended as
// parameters; the tenant predicate is always present.
func (r *manualTaskRepository) List(ctx context.Context, f manualtask.Filter) ([]*manualtask.Task, error) {
	if f.TenantID == "" {
		return nil, manualtask.ErrMissingTenantID
	}
	where := []string{"tenant_id=$1::uuid", "deleted_at IS NULL"}
	args := []any{f.TenantID}
	if f.BrandID != "" {
		args = append(args, f.BrandID)
		where = append(where, fmt.Sprintf("brand_id=$%d::uuid", len(args)))
	}
	if f.Status != "" {
		args = append(args, f.Status)
		where = append(where, fmt.Sprintf("status=$%d", len(args)))
	}
	if f.SupplierCode != "" {
		args = append(args, f.SupplierCode)
		where = append(where, fmt.Sprintf("supplier_code=$%d", len(args)))
	}
	args = append(args, f.Limit, f.Offset)
	query := `
		SELECT ` + manualTaskColumns + `
		FROM ordering.manual_fulfilment_tasks
		WHERE ` + strings.Join(where, " AND ") + fmt.Sprintf(`
		ORDER BY created_at, task_id
		LIMIT $%d OFFSET $%d`, len(args)-1, len(args))
	return r.query(ctx, query, args...)
}

func (r *manualTaskRepository) query(ctx context.Context, sql string, args ...any) ([]*manualtask.Task, error) {
	db := GetQueryer(ctx, r.pool)
	rows, err := db.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("manual task list: %w", err)
	}
	defer rows.Close()
	var out []*manualtask.Task
	for rows.Next() {
		t, err := scanManualTask(rows)
		if err != nil {
			return nil, fmt.Errorf("manual task scan: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Update persists exactly one task transition under an optimistic lock: the row
// is written only while its stored version is t.Version-1.
func (r *manualTaskRepository) Update(ctx context.Context, t *manualtask.Task) error {
	db := GetQueryer(ctx, r.pool)
	if t.UpdatedAt.IsZero() {
		t.UpdatedAt = time.Now().UTC()
	}
	cmd, err := db.Exec(ctx, `
		UPDATE ordering.manual_fulfilment_tasks
		SET status=$1, assigned_to=NULLIF($2,''), claimed_at=$3,
		    resolved_by=NULLIF($4,''), resolved_at=$5, resolution_reason=$6,
		    provider_reference=$7, network_identity=$8, operator_notes=$9,
		    evidence_id=$10, evidence_event_id=$11,
		    updated_at=$12, updated_by=NULLIF($13,''), causation_id=$14, version=$15
		WHERE task_id=$16::uuid AND tenant_id=$17::uuid AND version=$18
	`,
		t.Status, t.AssignedTo, t.ClaimedAt,
		t.ResolvedBy, t.ResolvedAt, t.ResolutionReason,
		t.ProviderReference, t.NetworkIdentity, t.OperatorNotes,
		t.EvidenceID, t.EvidenceEventID,
		t.UpdatedAt, t.UpdatedBy, t.CausationID, t.Version,
		t.TaskID, t.TenantID, t.Version-1,
	)
	if err != nil {
		return fmt.Errorf("manual task update: %w", err)
	}
	if cmd.RowsAffected() != 1 {
		return manualtask.ErrVersionConflict
	}
	return nil
}

func (r *manualTaskRepository) AppendAction(ctx context.Context, a *manualtask.Action) error {
	db := GetQueryer(ctx, r.pool)
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now().UTC()
	}
	return db.QueryRow(ctx, `
		INSERT INTO ordering.manual_fulfilment_task_actions (
			task_id, tenant_id, brand_id, action, from_status, to_status,
			actor, reason, data_residency_region, created_at, created_by,
			correlation_id, causation_id, trace_id, source_system
		) VALUES (
			$1::uuid, $2::uuid, $3::uuid, $4, $5, $6,
			$7, $8, $9, $10, $7,
			$11, $12, $13, NULLIF($14,'')
		) RETURNING action_id
	`,
		a.TaskID, a.TenantID, a.BrandID, a.Action, a.FromStatus, a.ToStatus,
		a.Actor, a.Reason, a.DataResidencyRegion, a.CreatedAt,
		a.CorrelationID, a.CausationID, a.TraceID, a.SourceSystem,
	).Scan(&a.ActionID)
}

func (r *manualTaskRepository) ListActions(ctx context.Context, tenantID, taskID string) ([]*manualtask.Action, error) {
	db := GetQueryer(ctx, r.pool)
	rows, err := db.Query(ctx, `
		SELECT action_id, task_id, tenant_id, brand_id, action, from_status, to_status,
		       actor, reason, data_residency_region, created_at,
		       correlation_id, causation_id, trace_id, COALESCE(source_system,'')
		FROM ordering.manual_fulfilment_task_actions
		WHERE tenant_id=$1::uuid AND task_id=$2::uuid
		ORDER BY created_at, action_id
	`, tenantID, taskID)
	if err != nil {
		return nil, fmt.Errorf("manual task actions: %w", err)
	}
	defer rows.Close()
	var out []*manualtask.Action
	for rows.Next() {
		var a manualtask.Action
		if err := rows.Scan(&a.ActionID, &a.TaskID, &a.TenantID, &a.BrandID, &a.Action,
			&a.FromStatus, &a.ToStatus, &a.Actor, &a.Reason, &a.DataResidencyRegion, &a.CreatedAt,
			&a.CorrelationID, &a.CausationID, &a.TraceID, &a.SourceSystem); err != nil {
			return nil, fmt.Errorf("manual task actions scan: %w", err)
		}
		out = append(out, &a)
	}
	return out, rows.Err()
}
