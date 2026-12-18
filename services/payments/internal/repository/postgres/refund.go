package postgres

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/payments/internal/domain/refund"
)

type refundRepository struct {
	pool *pgxpool.Pool
	// dispatchSlots bounds the connections held by dispatch locks to half the
	// pool. A lock holder still needs a connection to read and settle the
	// refund; without the bound, enough concurrent dispatches could hold every
	// connection and wait on each other for good.
	dispatchSlots chan struct{}
}

func NewRefundRepository(pool *pgxpool.Pool) refund.Repository {
	slots := int(pool.Config().MaxConns / 2)
	if slots < 1 {
		slots = 1
	}
	return &refundRepository{pool: pool, dispatchSlots: make(chan struct{}, slots)}
}

func (r *refundRepository) Create(ctx context.Context, rf *refund.Refund) error {
	db := GetQueryer(ctx, r.pool)
	if rf.RequestedAt.IsZero() {
		rf.RequestedAt = time.Now().UTC()
	}
	if rf.Version == 0 {
		rf.Version = 1
	}
	if rf.DataResidencyRegion == "" {
		rf.DataResidencyRegion = "us-east-1"
	}

	query := `
		INSERT INTO payments.refunds (
			refund_id, payment_intent_id, tenant_id, data_residency_region,
			refund_amount_minor_units, currency_code,
			reason_code, reason_description, provider_refund_id,
			status, idempotency_key, evidence_id, credit_note_id,
			correlation_id, requested_at, completed_at, version, simulated
		)
		VALUES (
			COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()),
			$2::uuid, $3::uuid, $4,
			$5, $6,
			$7, NULLIF($8, ''), NULLIF($9, ''),
			$10, $11, NULLIF($12, ''), NULLIF($13, ''),
			NULLIF($14, ''), $15, $16, $17, $18
		)
		RETURNING refund_id, requested_at
	`
	err := db.QueryRow(ctx, query,
		rf.ID, rf.PaymentIntentID, rf.TenantID, rf.DataResidencyRegion,
		rf.RefundAmountMinor, rf.CurrencyCode,
		rf.ReasonCode, rf.ReasonDescription, rf.ProviderRefundID,
		rf.Status, rf.IdempotencyKey, rf.EvidenceID, rf.CreditNoteID,
		rf.CorrelationID, rf.RequestedAt, nullableTime(rf.CompletedAt), rf.Version, rf.Simulated,
	).Scan(&rf.ID, &rf.RequestedAt)
	if err != nil {
		return fmt.Errorf("failed to create refund: %w", err)
	}
	return nil
}

func (r *refundRepository) Update(ctx context.Context, rf *refund.Refund) error {
	db := GetQueryer(ctx, r.pool)
	query := `
		UPDATE payments.refunds SET
			status = $1,
			reason_description = NULLIF($2, ''),
			provider_refund_id = NULLIF($3, ''),
			evidence_id = NULLIF($4, ''),
			credit_note_id = NULLIF($5, ''),
			completed_at = $6,
			version = $7,
			simulated = $11
		WHERE refund_id = $8::uuid AND tenant_id = $9::uuid AND version = $10
	`
	tag, err := db.Exec(ctx, query,
		rf.Status, rf.ReasonDescription, rf.ProviderRefundID, rf.EvidenceID, rf.CreditNoteID,
		nullableTime(rf.CompletedAt), rf.Version,
		rf.ID, rf.TenantID, rf.Version-1, rf.Simulated,
	)
	if err != nil {
		return fmt.Errorf("failed to update refund: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrConcurrencyConflict
	}
	return nil
}

func (r *refundRepository) GetByID(ctx context.Context, tenantID, id string) (*refund.Refund, error) {
	db := GetQueryer(ctx, r.pool)
	query := selectRefundColumns + ` WHERE refund_id = $1::uuid AND tenant_id = $2::uuid`
	rf, err := scanRefund(db.QueryRow(ctx, query, id, tenantID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return rf, nil
}

func (r *refundRepository) GetByIDForUpdate(ctx context.Context, tenantID, id string) (*refund.Refund, error) {
	db := GetQueryer(ctx, r.pool)
	query := selectRefundColumns + ` WHERE refund_id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`
	rf, err := scanRefund(db.QueryRow(ctx, query, id, tenantID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return rf, nil
}

func (r *refundRepository) FindByIdempotencyKey(ctx context.Context, tenantID, idempotencyKey string) (*refund.Refund, error) {
	db := GetQueryer(ctx, r.pool)
	query := selectRefundColumns + ` WHERE tenant_id = $1::uuid AND idempotency_key = $2`
	rf, err := scanRefund(db.QueryRow(ctx, query, tenantID, idempotencyKey))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return rf, nil
}

func (r *refundRepository) ListByIntent(ctx context.Context, tenantID, paymentIntentID string) ([]refund.Refund, error) {
	db := GetQueryer(ctx, r.pool)
	query := selectRefundColumns + ` WHERE tenant_id = $1::uuid AND payment_intent_id = $2::uuid ORDER BY requested_at DESC`
	rows, err := db.Query(ctx, query, tenantID, paymentIntentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []refund.Refund
	for rows.Next() {
		rf, err := scanRefund(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *rf)
	}
	return out, rows.Err()
}

func (r *refundRepository) SumRefundedMinor(ctx context.Context, tenantID, paymentIntentID string) (int64, error) {
	db := GetQueryer(ctx, r.pool)
	var sum int64
	err := db.QueryRow(ctx,
		`SELECT COALESCE(SUM(refund_amount_minor_units), 0) FROM payments.refunds
		 WHERE tenant_id = $1::uuid AND payment_intent_id = $2::uuid AND status <> 'FAILED'`,
		tenantID, paymentIntentID).Scan(&sum)
	return sum, err
}

func (r *refundRepository) SumSettledMinor(ctx context.Context, tenantID, paymentIntentID string) (int64, error) {
	db := GetQueryer(ctx, r.pool)
	var sum int64
	err := db.QueryRow(ctx,
		`SELECT COALESCE(SUM(refund_amount_minor_units), 0) FROM payments.refunds
		 WHERE tenant_id = $1::uuid AND payment_intent_id = $2::uuid AND status IN ('PROCESSING','COMPLETED')`,
		tenantID, paymentIntentID).Scan(&sum)
	return sum, err
}

// TryLockDispatch takes a Postgres session advisory lock keyed on the refund,
// on a connection of its own that is held until unlock. It does not wait: a
// lock held elsewhere returns ok=false at once. If the connection is lost the
// server drops the lock with the session, so a crashed replica never leaves a
// refund locked. When half the pool is already held by dispatch locks it waits
// for one to be returned, for as long as ctx allows.
func (r *refundRepository) TryLockDispatch(ctx context.Context, tenantID, refundID string) (func(), bool, error) {
	select {
	case r.dispatchSlots <- struct{}{}:
	case <-ctx.Done():
		return nil, false, fmt.Errorf("refund dispatch lock: waiting for a slot: %w", ctx.Err())
	}
	freeSlot := func() { <-r.dispatchSlots }
	conn, err := r.pool.Acquire(ctx)
	if err != nil {
		freeSlot()
		return nil, false, fmt.Errorf("refund dispatch lock: acquire connection: %w", err)
	}
	key := "payments.refund_dispatch:" + tenantID + ":" + refundID
	var ok bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtextextended($1, 0))`, key).Scan(&ok); err != nil {
		conn.Release()
		freeSlot()
		return nil, false, fmt.Errorf("refund dispatch lock: %w", err)
	}
	if !ok {
		conn.Release()
		freeSlot()
		return nil, false, nil
	}
	var once sync.Once
	unlock := func() {
		once.Do(func() {
			defer freeSlot()
			// Unlocked even when the request was cancelled. If the unlock
			// cannot be confirmed the connection is closed, which ends the
			// session and its lock, rather than returned to the pool holding it.
			uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			var released bool
			if err := conn.QueryRow(uctx, `SELECT pg_advisory_unlock(hashtextextended($1, 0))`, key).Scan(&released); err != nil || !released {
				_ = conn.Hijack().Close(uctx)
				return
			}
			conn.Release()
		})
	}
	return unlock, true, nil
}

const selectRefundColumns = `
	SELECT refund_id, payment_intent_id, tenant_id, data_residency_region,
	       refund_amount_minor_units, currency_code,
	       reason_code, reason_description, provider_refund_id,
	       status, idempotency_key, evidence_id, credit_note_id,
	       correlation_id, requested_at, completed_at, version, simulated
	FROM payments.refunds`

func scanRefund(row rowScanner) (*refund.Refund, error) {
	var rf refund.Refund
	var reasonDesc, providerRefundID, evidenceID, creditNoteID, correlationID *string
	var completedAt *time.Time
	err := row.Scan(
		&rf.ID, &rf.PaymentIntentID, &rf.TenantID, &rf.DataResidencyRegion,
		&rf.RefundAmountMinor, &rf.CurrencyCode,
		&rf.ReasonCode, &reasonDesc, &providerRefundID,
		&rf.Status, &rf.IdempotencyKey, &evidenceID, &creditNoteID,
		&correlationID, &rf.RequestedAt, &completedAt, &rf.Version, &rf.Simulated,
	)
	if err != nil {
		return nil, err
	}
	rf.ReasonDescription = derefString(reasonDesc)
	rf.ProviderRefundID = derefString(providerRefundID)
	rf.EvidenceID = derefString(evidenceID)
	rf.CreditNoteID = derefString(creditNoteID)
	rf.CorrelationID = derefString(correlationID)
	rf.CompletedAt = completedAt
	return &rf, nil
}
