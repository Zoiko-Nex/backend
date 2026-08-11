package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/integration-ecosystem/internal/domain/webhook"
)

// DeliveryAttempt persistence — ED-2026-08 §7.2.
//
// Append-only history: a row is created when an attempt is scheduled/started and
// completed once. It is never rewritten, so "what did we send and what came back"
// survives later configuration changes.

type webhookAttemptRepository struct {
	pool *pgxpool.Pool
}

func NewWebhookAttemptRepository(pool *pgxpool.Pool) webhook.AttemptRepository {
	return &webhookAttemptRepository{pool: pool}
}

const attemptColumns = `
	attempt_id, delivery_id, event_id, tenant_id, subscription_id,
	endpoint_version, attempt_no, scheduled_at, started_at, completed_at,
	outcome_class, COALESCE(http_status,0), COALESCE(latency_ms,0),
	COALESCE(network_error_class,''), COALESCE(breaker_state,''),
	COALESCE(response_fingerprint,''), COALESCE(signing_key_id,''),
	COALESCE(evidence_ref,''), COALESCE(correlation_id,''), created_at`

func (r *webhookAttemptRepository) Create(ctx context.Context, a *webhook.DeliveryAttempt) error {
	var id string
	err := r.pool.QueryRow(ctx, `
		INSERT INTO integration.webhook_delivery_attempts (
			delivery_id, event_id, tenant_id, subscription_id,
			endpoint_version, attempt_no, scheduled_at, started_at,
			outcome_class, breaker_state, signing_key_id, correlation_id
		) VALUES (
			$1::uuid, $2, $3::uuid, $4::uuid, $5, $6, $7, $8, $9,
			NULLIF($10,''), NULLIF($11,''), NULLIF($12,'')
		)
		ON CONFLICT (delivery_id, attempt_no) DO NOTHING
		RETURNING attempt_id::text
	`,
		a.DeliveryID, a.EventID, a.TenantID, a.SubscriptionID,
		a.EndpointVersion, a.AttemptNo, a.ScheduledAt, a.StartedAt,
		a.OutcomeClass, a.BreakerState, a.SigningKeyID, a.CorrelationID,
	).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		// A row for this (delivery, attempt_no) already exists — another replica
		// claimed and recorded it. Not an error: the claim itself is what
		// serialises attempts, and duplicating history would be worse.
		return nil
	}
	if err != nil {
		return err
	}
	a.AttemptID = id
	return nil
}

// Complete fills in the outcome once the attempt has finished.
func (r *webhookAttemptRepository) Complete(ctx context.Context, a *webhook.DeliveryAttempt) error {
	if a.AttemptID == "" {
		// Created via the ON CONFLICT path; address the row by its natural key.
		_, err := r.pool.Exec(ctx, `
			UPDATE integration.webhook_delivery_attempts SET
				completed_at         = $1,
				outcome_class        = $2,
				http_status          = NULLIF($3,0),
				latency_ms           = NULLIF($4,0),
				network_error_class  = NULLIF($5,''),
				breaker_state        = NULLIF($6,''),
				response_fingerprint = NULLIF($7,''),
				evidence_ref         = NULLIF($8,'')
			WHERE delivery_id = $9::uuid AND attempt_no = $10
		`,
			a.CompletedAt, a.OutcomeClass, a.HTTPStatus, a.LatencyMs,
			a.NetworkErrorClass, a.BreakerState, a.ResponseFingerprint, a.EvidenceRef,
			a.DeliveryID, a.AttemptNo,
		)
		return err
	}
	_, err := r.pool.Exec(ctx, `
		UPDATE integration.webhook_delivery_attempts SET
			completed_at         = $1,
			outcome_class        = $2,
			http_status          = NULLIF($3,0),
			latency_ms           = NULLIF($4,0),
			network_error_class  = NULLIF($5,''),
			breaker_state        = NULLIF($6,''),
			response_fingerprint = NULLIF($7,''),
			evidence_ref         = NULLIF($8,'')
		WHERE attempt_id = $9::uuid
	`,
		a.CompletedAt, a.OutcomeClass, a.HTTPStatus, a.LatencyMs,
		a.NetworkErrorClass, a.BreakerState, a.ResponseFingerprint, a.EvidenceRef,
		a.AttemptID,
	)
	return err
}

func (r *webhookAttemptRepository) ListByDelivery(ctx context.Context, deliveryID string) ([]webhook.DeliveryAttempt, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT `+attemptColumns+`
		FROM integration.webhook_delivery_attempts
		WHERE delivery_id = $1::uuid AND tenant_id = $2::uuid
		ORDER BY attempt_no
	`, deliveryID, GetTenantID(ctx))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanAttempts(rows)
}

func (r *webhookAttemptRepository) ListByTenant(ctx context.Context, outcomeClass string, limit int) ([]webhook.DeliveryAttempt, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	query := `SELECT ` + attemptColumns + `
		FROM integration.webhook_delivery_attempts
		WHERE tenant_id = $1::uuid`
	args := []any{GetTenantID(ctx)}
	if outcomeClass != "" {
		query += ` AND outcome_class = $2`
		args = append(args, outcomeClass)
	}
	query += ` ORDER BY created_at DESC LIMIT ` + itoa(limit)

	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanAttempts(rows)
}

func scanAttempts(rows pgx.Rows) ([]webhook.DeliveryAttempt, error) {
	var out []webhook.DeliveryAttempt
	for rows.Next() {
		a := webhook.DeliveryAttempt{}
		var started, completed *time.Time
		err := rows.Scan(
			&a.AttemptID, &a.DeliveryID, &a.EventID, &a.TenantID, &a.SubscriptionID,
			&a.EndpointVersion, &a.AttemptNo, &a.ScheduledAt, &started, &completed,
			&a.OutcomeClass, &a.HTTPStatus, &a.LatencyMs,
			&a.NetworkErrorClass, &a.BreakerState,
			&a.ResponseFingerprint, &a.SigningKeyID,
			&a.EvidenceRef, &a.CorrelationID, &a.CreatedAt,
		)
		if err != nil {
			return nil, err
		}
		a.StartedAt = started
		a.CompletedAt = completed
		out = append(out, a)
	}
	return out, rows.Err()
}

// ErasePayloads implements the §8.4 retention sweep on the delivery repository.
// Defined here alongside the attempt store because both are retention concerns.
func (r *webhookDeliveryRepository) ErasePayloads(ctx context.Context, now time.Time, limit int) (int, error) {
	if limit <= 0 || limit > 5000 {
		limit = 500
	}
	// The delivery row and its attempt history survive; only the canonical body
	// is removed. §8.4 forbids fabricating an empty business event afterwards,
	// which is why payload_erased is recorded rather than leaving an empty
	// payload that would look replayable.
	tag, err := r.pool.Exec(ctx, `
		UPDATE integration.webhook_deliveries
		SET payload_json      = '{}'::jsonb,
		    payload_erased    = TRUE,
		    payload_erased_at = $1,
		    updated_at        = NOW()
		WHERE delivery_id IN (
			SELECT delivery_id
			FROM integration.webhook_deliveries
			WHERE payload_erased = FALSE
			  AND retention_expires_at IS NOT NULL
			  AND retention_expires_at <= $1
			ORDER BY retention_expires_at
			LIMIT `+itoa(limit)+`
		)
	`, now.UTC())
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}
