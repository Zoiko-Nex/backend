package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/integration-ecosystem/internal/domain/dlq"
)

// DLQActionRepository records the INT-REL-005/006 governance around a replay or
// a write-off.
type DLQActionRepository struct {
	pool *pgxpool.Pool
}

// NewDLQActionRepository builds the repository over the given pool.
func NewDLQActionRepository(pool *pgxpool.Pool) *DLQActionRepository {
	return &DLQActionRepository{pool: pool}
}

// Record inserts an action. A REPLAY arrives already EXECUTED; a WRITE_OFF
// arrives PENDING_APPROVAL and needs a second identity to move.
func (r *DLQActionRepository) Record(ctx context.Context, a dlq.Action) (string, error) {
	db := GetQueryer(ctx, r.pool)

	var executedAt any
	if a.Status == dlq.ActionExecuted {
		executedAt = time.Now().UTC()
	}

	var id string
	err := db.QueryRow(ctx, `
		INSERT INTO integration.dlq_actions
		    (dlq_id, tenant_id, action_type, reason, case_reference,
		     requested_by, status, executed_at, correlation_id)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9)
		RETURNING action_id`,
		a.DLQID, a.TenantID, string(a.ActionType), a.Reason, a.CaseReference,
		a.RequestedBy, string(a.Status), executedAt, nullIfEmpty(a.CorrelationID),
	).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("record dlq action: %w", err)
	}
	return id, nil
}

// Get loads one action, scoped to the caller's tenant like every other read here.
func (r *DLQActionRepository) Get(ctx context.Context, actionID string) (*dlq.Action, error) {
	db := GetQueryer(ctx, r.pool)

	var (
		a          dlq.Action
		actionType string
		status     string
		approvedBy *string
	)
	err := db.QueryRow(ctx, `
		SELECT action_id, dlq_id, tenant_id, action_type, reason, case_reference,
		       requested_by, approved_by, status
		  FROM integration.dlq_actions
		 WHERE action_id = $1::uuid AND tenant_id = $2::uuid`,
		actionID, GetTenantID(ctx),
	).Scan(&a.ActionID, &a.DLQID, &a.TenantID, &actionType, &a.Reason,
		&a.CaseReference, &a.RequestedBy, &approvedBy, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get dlq action: %w", err)
	}

	a.ActionType = dlq.ActionType(actionType)
	a.Status = dlq.ActionStatus(status)
	if approvedBy != nil {
		a.ApprovedBy = *approvedBy
	}
	return &a, nil
}

// Approve records the checker's decision and marks the action executed.
//
// The maker-checker rule is a CHECK constraint, so a self-approval fails here as
// a constraint violation rather than depending on a comparison in the use case.
// It is translated into a domain error so the caller can answer 409 rather than
// surfacing a database error to an operator.
func (r *DLQActionRepository) Approve(ctx context.Context, actionID, approver string) error {
	db := GetQueryer(ctx, r.pool)

	tag, err := db.Exec(ctx, `
		UPDATE integration.dlq_actions
		   SET approved_by = $3, approved_at = NOW(), status = 'EXECUTED', executed_at = NOW()
		 WHERE action_id = $1::uuid
		   AND tenant_id = $2::uuid
		   AND status = 'PENDING_APPROVAL'`,
		actionID, GetTenantID(ctx), approver)

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23514" &&
		pgErr.ConstraintName == "ck_dlq_action_maker_checker" {
		return dlq.ErrSelfApproval
	}
	if err != nil {
		return fmt.Errorf("approve dlq action: %w", err)
	}
	if tag.RowsAffected() == 0 {
		// Either it does not exist for this tenant, or it is no longer pending.
		// Both mean the same thing to the caller: there is nothing to approve.
		return dlq.ErrActionNotPending
	}
	return nil
}

// ListForRecord returns the action history for one DLQ record.
func (r *DLQActionRepository) ListForRecord(ctx context.Context, dlqID string) ([]dlq.Action, error) {
	db := GetQueryer(ctx, r.pool)

	rows, err := db.Query(ctx, `
		SELECT action_id, dlq_id, tenant_id, action_type, reason, case_reference,
		       requested_by, COALESCE(approved_by, ''), status, requested_at
		  FROM integration.dlq_actions
		 WHERE dlq_id = $1::uuid AND tenant_id = $2::uuid
		 ORDER BY requested_at DESC`,
		dlqID, GetTenantID(ctx))
	if err != nil {
		return nil, fmt.Errorf("list dlq actions: %w", err)
	}
	defer rows.Close()

	out := make([]dlq.Action, 0)
	for rows.Next() {
		var (
			a                  dlq.Action
			actionType, status string
		)
		if err := rows.Scan(&a.ActionID, &a.DLQID, &a.TenantID, &actionType, &a.Reason,
			&a.CaseReference, &a.RequestedBy, &a.ApprovedBy, &status, &a.RequestedAt); err != nil {
			return nil, fmt.Errorf("scan dlq action: %w", err)
		}
		a.ActionType = dlq.ActionType(actionType)
		a.Status = dlq.ActionStatus(status)
		out = append(out, a)
	}
	return out, rows.Err()
}

var _ dlq.ActionRepository = (*DLQActionRepository)(nil)
