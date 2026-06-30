package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/custmr-lfc-kyc/internal/domain/lifecycle"
)

type lifecycleRepository struct {
	pool *pgxpool.Pool
}

func NewLifecycleRepository(pool *pgxpool.Pool) lifecycle.LifecycleRepository {
	return &lifecycleRepository{pool: pool}
}

func (r *lifecycleRepository) Create(ctx context.Context, e *lifecycle.LifecycleEvent) error {
	db := GetQueryer(ctx, r.pool)
	if e.OccurredAt.IsZero() {
		e.OccurredAt = time.Now().UTC()
	}
	return db.QueryRow(ctx, `
		INSERT INTO kyc.lifecycle_events (
			event_id, customer_id, tenant_id, brand_id,
			event_type, from_status, to_status,
			actor, reason, metadata,
			correlation_id, trace_id, occurred_at
		) VALUES (
			COALESCE(NULLIF($1,'')::uuid, gen_random_uuid()),
			$2::uuid, $3::uuid, $4::uuid,
			$5, $6, $7,
			$8, $9, NULLIF($10,'')::jsonb,
			$11, $12, $13
		) RETURNING event_id, occurred_at
	`,
		e.EventID, e.CustomerID, e.TenantID, e.BrandID,
		e.EventType, e.FromStatus, e.ToStatus,
		e.Actor, e.Reason, e.Metadata,
		e.CorrelationID, e.TraceID, e.OccurredAt,
	).Scan(&e.EventID, &e.OccurredAt)
}

func (r *lifecycleRepository) GetByID(ctx context.Context, tenantID, eventID string) (*lifecycle.LifecycleEvent, error) {
	db := GetQueryer(ctx, r.pool)
	var e lifecycle.LifecycleEvent
	err := db.QueryRow(ctx, `
		SELECT event_id, customer_id, tenant_id, brand_id,
		       event_type, COALESCE(from_status,''), COALESCE(to_status,''),
		       COALESCE(actor,''), COALESCE(reason,''), COALESCE(metadata,''),
		       COALESCE(correlation_id,''), COALESCE(trace_id,''),
		       occurred_at
		FROM kyc.lifecycle_events
		WHERE event_id=$1::uuid AND tenant_id=$2::uuid
	`, eventID, tenantID).Scan(
		&e.EventID, &e.CustomerID, &e.TenantID, &e.BrandID,
		&e.EventType, &e.FromStatus, &e.ToStatus,
		&e.Actor, &e.Reason, &e.Metadata,
		&e.CorrelationID, &e.TraceID,
		&e.OccurredAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("lifecycle event get: %w", err)
	}
	return &e, nil
}

func (r *lifecycleRepository) ListByCustomerID(ctx context.Context, tenantID, customerID string, limit, offset int) ([]*lifecycle.LifecycleEvent, error) {
	db := GetQueryer(ctx, r.pool)
	rows, err := db.Query(ctx, `
		SELECT event_id, customer_id, tenant_id, brand_id,
		       event_type, COALESCE(from_status,''), COALESCE(to_status,''),
		       COALESCE(actor,''), COALESCE(reason,''), COALESCE(metadata,''),
		       COALESCE(correlation_id,''), COALESCE(trace_id,''),
		       occurred_at
		FROM kyc.lifecycle_events
		WHERE customer_id=$1::uuid AND tenant_id=$2::uuid
		ORDER BY occurred_at DESC LIMIT $3 OFFSET $4
	`, customerID, tenantID, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("lifecycle list: %w", err)
	}
	defer rows.Close()

	var events []*lifecycle.LifecycleEvent
	for rows.Next() {
		var e lifecycle.LifecycleEvent
		if err := rows.Scan(
			&e.EventID, &e.CustomerID, &e.TenantID, &e.BrandID,
			&e.EventType, &e.FromStatus, &e.ToStatus,
			&e.Actor, &e.Reason, &e.Metadata,
			&e.CorrelationID, &e.TraceID,
			&e.OccurredAt,
		); err != nil {
			return nil, fmt.Errorf("lifecycle row scan: %w", err)
		}
		events = append(events, &e)
	}
	return events, rows.Err()
}
