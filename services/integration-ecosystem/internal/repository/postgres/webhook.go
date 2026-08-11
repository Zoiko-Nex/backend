package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/integration-ecosystem/internal/domain/webhook"
)

// ─── Subscriptions ────────────────────────────────────────────────────────────

type webhookSubscriptionRepository struct {
	pool *pgxpool.Pool
}

func NewWebhookSubscriptionRepository(pool *pgxpool.Pool) webhook.SubscriptionRepository {
	return &webhookSubscriptionRepository{pool: pool}
}

const subscriptionColumns = `
	subscription_id, tenant_id, brand_id, data_residency_region, callback_url,
	event_types, COALESCE(description,''), secret_hash, secret_ciphertext, secret_rotated_at,
	status, consecutive_failures, last_success_at, last_failure_at,
	COALESCE(last_failure_reason,''), COALESCE(correlation_id,''),
	created_at, updated_at, version,
	COALESCE(signing_key_id,'v1'), COALESCE(prev_secret_hash,''), COALESCE(prev_secret_ciphertext,''),
	COALESCE(prev_signing_key_id,''), prev_secret_expires_at,
	COALESCE(endpoint_version,1), COALESCE(consecutive_410,0),
	COALESCE(replay_retention_days,30), COALESCE(suspended_reason,'')`

func (r *webhookSubscriptionRepository) Create(ctx context.Context, s *webhook.Subscription) error {
	db := GetQueryer(ctx, r.pool)
	_, err := db.Exec(ctx, `
		INSERT INTO integration.webhook_subscriptions (
			subscription_id, tenant_id, brand_id, data_residency_region, callback_url,
			event_types, description, secret_hash, secret_ciphertext, status,
			correlation_id, created_at, updated_at, version,
			signing_key_id, endpoint_version, replay_retention_days
		) VALUES (
			$1::uuid, $2::uuid,
			COALESCE(NULLIF($3,'')::uuid,'00000000-0000-0000-0000-000000000000'::uuid),
			$4, $5, $6, NULLIF($7,''), $8, $9, $10, NULLIF($11,''), $12, $13, $14,
			$15, $16, $17
		)`,
		s.SubscriptionID, s.TenantID, s.BrandID, s.DataResidencyRegion, s.CallbackURL,
		s.EventTypes, s.Description, s.SecretHash, s.SecretCiphertext, s.Status,
		s.CorrelationID, s.CreatedAt, s.UpdatedAt, s.Version,
		s.SigningKeyID, s.EndpointVersion, s.ReplayRetentionDays,
	)
	return err
}

func (r *webhookSubscriptionRepository) GetByID(ctx context.Context, id string) (*webhook.Subscription, error) {
	db := GetQueryer(ctx, r.pool)
	row := db.QueryRow(ctx, `
		SELECT `+subscriptionColumns+`
		FROM integration.webhook_subscriptions
		WHERE subscription_id = $1::uuid AND tenant_id = $2::uuid
	`, id, GetTenantID(ctx))
	return scanSubscription(row)
}

// GetForDispatch deliberately skips tenant scoping: the dispatcher is a
// background worker with no request context. It is unreachable from any
// tenant-facing route.
func (r *webhookSubscriptionRepository) GetForDispatch(ctx context.Context, id string) (*webhook.Subscription, error) {
	row := r.pool.QueryRow(ctx, `
		SELECT `+subscriptionColumns+`
		FROM integration.webhook_subscriptions
		WHERE subscription_id = $1::uuid
	`, id)
	return scanSubscription(row)
}

func (r *webhookSubscriptionRepository) ListByTenant(ctx context.Context, status string) ([]webhook.Subscription, error) {
	db := GetQueryer(ctx, r.pool)
	query := `SELECT ` + subscriptionColumns + `
		FROM integration.webhook_subscriptions
		WHERE tenant_id = $1::uuid`
	args := []any{GetTenantID(ctx)}
	if status != "" {
		query += ` AND status = $2`
		args = append(args, status)
	}
	query += ` ORDER BY created_at DESC`

	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []webhook.Subscription
	for rows.Next() {
		s, err := scanSubscription(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *s)
	}
	return out, rows.Err()
}

// ListActiveForEvent narrows in SQL where it is cheap (tenant + ACTIVE) and lets
// the domain apply the filter semantics, so wildcard matching has exactly one
// implementation (webhook.Subscription.WantsEvent) rather than one here in SQL
// and another in Go that can drift apart.
func (r *webhookSubscriptionRepository) ListActiveForEvent(ctx context.Context, tenantID, eventType string) ([]webhook.Subscription, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT `+subscriptionColumns+`
		FROM integration.webhook_subscriptions
		WHERE tenant_id = $1::uuid AND status = $2
	`, tenantID, webhook.StatusActive)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []webhook.Subscription
	for rows.Next() {
		s, err := scanSubscription(rows)
		if err != nil {
			return nil, err
		}
		if s.WantsEvent(eventType) {
			out = append(out, *s)
		}
	}
	return out, rows.Err()
}

func (r *webhookSubscriptionRepository) Update(ctx context.Context, s *webhook.Subscription) error {
	db := GetQueryer(ctx, r.pool)
	tag, err := db.Exec(ctx, `
		UPDATE integration.webhook_subscriptions SET
			callback_url      = $1,
			event_types       = $2,
			description       = NULLIF($3,''),
			secret_hash       = $4,
			secret_ciphertext = $5,
			secret_rotated_at = $6,
			status            = $7,
			updated_at        = $8,
			signing_key_id         = $12,
			prev_secret_hash       = NULLIF($13,''),
			prev_secret_ciphertext = NULLIF($14,''),
			prev_signing_key_id    = NULLIF($15,''),
			prev_secret_expires_at = $16,
			endpoint_version       = $17,
			consecutive_410        = $18,
			replay_retention_days  = $19,
			suspended_reason       = NULLIF($20,''),
			version           = version + 1
		WHERE subscription_id = $9::uuid AND tenant_id = $10::uuid AND version = $11
	`,
		s.CallbackURL, s.EventTypes, s.Description, s.SecretHash, s.SecretCiphertext, s.SecretRotatedAt,
		s.Status, time.Now().UTC(), s.SubscriptionID, s.TenantID, s.Version,
		s.SigningKeyID, s.PrevSecretHash, s.PrevSecretCiphertext, s.PrevSigningKeyID,
		s.PrevSecretExpiresAt, s.EndpointVersion, s.Consecutive410,
		s.ReplayRetentionDays, s.SuspendedReason,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errors.New("subscription update failed: record not found or version conflict")
	}
	s.Version++
	return nil
}

func (r *webhookSubscriptionRepository) Delete(ctx context.Context, id string) error {
	db := GetQueryer(ctx, r.pool)
	tag, err := db.Exec(ctx, `
		DELETE FROM integration.webhook_subscriptions
		WHERE subscription_id = $1::uuid AND tenant_id = $2::uuid
	`, id, GetTenantID(ctx))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errors.New("subscription not found")
	}
	return nil
}

// RecordOutcome folds the attempt result into the subscription's health counters
// in a single statement, so two dispatcher replicas finishing at the same instant
// cannot lose one another's increment (read-modify-write in Go would).
func (r *webhookSubscriptionRepository) RecordOutcome(ctx context.Context, id string, success bool, reason string, pauseThreshold int) (bool, error) {
	if success {
		_, err := r.pool.Exec(ctx, `
			UPDATE integration.webhook_subscriptions
			SET consecutive_failures = 0, last_success_at = NOW(),
			    last_failure_reason = NULL, updated_at = NOW()
			WHERE subscription_id = $1::uuid
		`, id)
		return false, err
	}

	var failures int
	var status string
	err := r.pool.QueryRow(ctx, `
		UPDATE integration.webhook_subscriptions
		SET consecutive_failures = consecutive_failures + 1,
		    last_failure_at      = NOW(),
		    last_failure_reason  = LEFT($2, 500),
		    status = CASE
		        WHEN $3 > 0 AND consecutive_failures + 1 >= $3 AND status = $4 THEN $5
		        ELSE status
		    END,
		    updated_at = NOW()
		WHERE subscription_id = $1::uuid
		RETURNING consecutive_failures, status
	`, id, reason, pauseThreshold, webhook.StatusActive, webhook.StatusPaused).Scan(&failures, &status)
	if err != nil {
		return false, err
	}
	return status == webhook.StatusPaused && pauseThreshold > 0 && failures >= pauseThreshold, nil
}

func scanSubscription(s scanner) (*webhook.Subscription, error) {
	sub := &webhook.Subscription{}
	var rotatedAt, lastSuccess, lastFailure, prevSecretExpires *time.Time
	err := s.Scan(
		&sub.SubscriptionID, &sub.TenantID, &sub.BrandID, &sub.DataResidencyRegion, &sub.CallbackURL,
		&sub.EventTypes, &sub.Description, &sub.SecretHash, &sub.SecretCiphertext, &rotatedAt,
		&sub.Status, &sub.ConsecutiveFailures, &lastSuccess, &lastFailure,
		&sub.LastFailureReason, &sub.CorrelationID,
		&sub.CreatedAt, &sub.UpdatedAt, &sub.Version,
		&sub.SigningKeyID, &sub.PrevSecretHash, &sub.PrevSecretCiphertext,
		&sub.PrevSigningKeyID, &prevSecretExpires,
		&sub.EndpointVersion, &sub.Consecutive410,
		&sub.ReplayRetentionDays, &sub.SuspendedReason,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	sub.SecretRotatedAt = rotatedAt
	sub.PrevSecretExpiresAt = prevSecretExpires
	sub.LastSuccessAt = lastSuccess
	sub.LastFailureAt = lastFailure
	return sub, nil
}

// ─── Deliveries ───────────────────────────────────────────────────────────────

type webhookDeliveryRepository struct {
	pool *pgxpool.Pool
}

func NewWebhookDeliveryRepository(pool *pgxpool.Pool) webhook.DeliveryRepository {
	return &webhookDeliveryRepository{pool: pool}
}

const deliveryColumns = `
	delivery_id, subscription_id, tenant_id, data_residency_region,
	event_id, event_type, payload_json::text, status, attempts, max_attempts,
	next_attempt_at, last_attempt_at, COALESCE(response_status,0),
	COALESCE(response_summary,''), COALESCE(dlq_id::text,''),
	COALESCE(correlation_id,''), created_at, updated_at,
	first_failed_at, deadline_at, COALESCE(outcome_class,''), COALESCE(parked_reason,''),
	COALESCE(final_attempt_made,false), COALESCE(consecutive_410,0),
	COALESCE(payload_erased,false), payload_erased_at, retention_expires_at,
	COALESCE(endpoint_version,1)`

// Create is idempotent on (subscription_id, event_id): replaying the same event
// through fan-out must not queue a second delivery. created=false means the row
// already existed.
func (r *webhookDeliveryRepository) Create(ctx context.Context, d *webhook.Delivery) (bool, error) {
	db := GetQueryer(ctx, r.pool)
	var id string
	err := db.QueryRow(ctx, `
		INSERT INTO integration.webhook_deliveries (
			subscription_id, tenant_id, data_residency_region,
			event_id, event_type, payload_json, status,
			attempts, max_attempts, next_attempt_at, correlation_id,
			created_at, updated_at, endpoint_version, retention_expires_at
		) VALUES (
			$1::uuid, $2::uuid, $3, $4, $5, $6::jsonb, $7, $8, $9, $10, NULLIF($11,''), $12, $13,
			$14, $15
		)
		ON CONFLICT (subscription_id, event_id) DO NOTHING
		RETURNING delivery_id::text
	`,
		d.SubscriptionID, d.TenantID, d.DataResidencyRegion,
		d.EventID, d.EventType, d.PayloadJSON, d.Status,
		d.Attempts, d.MaxAttempts, d.NextAttemptAt, d.CorrelationID,
		d.CreatedAt, d.UpdatedAt, d.EndpointVersion, d.RetentionExpiresAt,
	).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	d.DeliveryID = id
	return true, nil
}

func (r *webhookDeliveryRepository) GetByID(ctx context.Context, id string) (*webhook.Delivery, error) {
	db := GetQueryer(ctx, r.pool)
	row := db.QueryRow(ctx, `
		SELECT `+deliveryColumns+`
		FROM integration.webhook_deliveries
		WHERE delivery_id = $1::uuid AND tenant_id = $2::uuid
	`, id, GetTenantID(ctx))
	return scanDelivery(row)
}

func (r *webhookDeliveryRepository) ListByTenant(ctx context.Context, subscriptionID, status string, limit int) ([]webhook.Delivery, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	query := `SELECT ` + deliveryColumns + `
		FROM integration.webhook_deliveries
		WHERE tenant_id = $1::uuid`
	args := []any{GetTenantID(ctx)}
	if subscriptionID != "" {
		query += ` AND subscription_id = $` + itoa(len(args)+1) + `::uuid`
		args = append(args, subscriptionID)
	}
	if status != "" {
		query += ` AND status = $` + itoa(len(args)+1)
		args = append(args, status)
	}
	query += ` ORDER BY created_at DESC LIMIT ` + itoa(limit)

	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []webhook.Delivery
	for rows.Next() {
		d, err := scanDelivery(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

func (r *webhookDeliveryRepository) Update(ctx context.Context, d *webhook.Delivery) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE integration.webhook_deliveries SET
			status             = $1,
			attempts           = $2,
			next_attempt_at    = $3,
			last_attempt_at    = $4,
			response_status    = NULLIF($5,0),
			response_summary   = NULLIF($6,''),
			dlq_id             = NULLIF($7,'')::uuid,
			first_failed_at    = $9,
			deadline_at        = $10,
			outcome_class      = NULLIF($11,''),
			parked_reason      = NULLIF($12,''),
			final_attempt_made = $13,
			consecutive_410    = $14,
			payload_erased     = $15,
			payload_erased_at  = $16,
			updated_at         = NOW()
		WHERE delivery_id = $8::uuid
	`,
		d.Status, d.Attempts, d.NextAttemptAt, d.LastAttemptAt,
		d.ResponseStatus, d.ResponseSummary, d.DLQID, d.DeliveryID,
		d.FirstFailedAt, d.DeadlineAt, d.OutcomeClass, d.ParkedReason,
		d.FinalAttemptMade, d.Consecutive410, d.PayloadErased, d.PayloadErasedAt,
	)
	return err
}

// ClaimDue uses FOR UPDATE SKIP LOCKED so multiple dispatcher replicas can share
// the queue without handing the same delivery to two of them — the classic
// safe-worker-pool pattern in Postgres.
func (r *webhookDeliveryRepository) ClaimDue(ctx context.Context, limit int, now time.Time) ([]webhook.Delivery, error) {
	if limit <= 0 {
		limit = 25
	}
	rows, err := r.pool.Query(ctx, `
		WITH due AS (
			SELECT delivery_id
			FROM integration.webhook_deliveries
			WHERE status IN ($1, $2) AND next_attempt_at <= $3
			ORDER BY next_attempt_at
			LIMIT `+itoa(limit)+`
			FOR UPDATE SKIP LOCKED
		)
		UPDATE integration.webhook_deliveries d
		SET status = $4, updated_at = NOW()
		FROM due
		WHERE d.delivery_id = due.delivery_id
		RETURNING `+deliveryPrefixed("d")+`
	`, webhook.DeliveryPending, webhook.DeliveryFailed, now, webhook.DeliveryInFlight)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []webhook.Delivery
	for rows.Next() {
		d, err := scanDelivery(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

func (r *webhookDeliveryRepository) Requeue(ctx context.Context, id string) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE integration.webhook_deliveries
		SET status = $1, updated_at = NOW()
		WHERE delivery_id = $2::uuid AND status = $3
	`, webhook.DeliveryPending, id, webhook.DeliveryInFlight)
	return err
}

// ReleaseStale recovers rows a crashed replica left IN_FLIGHT. Without it those
// deliveries would never be retried and never dead-letter — they would simply
// stop, silently, which is the worst outcome for an event the tenant is waiting on.
func (r *webhookDeliveryRepository) ReleaseStale(ctx context.Context, olderThan time.Duration) (int, error) {
	cutoff := time.Now().UTC().Add(-olderThan)
	tag, err := r.pool.Exec(ctx, `
		UPDATE integration.webhook_deliveries
		SET status = $1, updated_at = NOW()
		WHERE status = $2 AND updated_at < $3
	`, webhook.DeliveryPending, webhook.DeliveryInFlight, cutoff)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// deliveryPrefixed renders the delivery column list qualified with a table alias,
// for the RETURNING clause of the claim statement.
func deliveryPrefixed(alias string) string {
	return alias + `.delivery_id, ` + alias + `.subscription_id, ` + alias + `.tenant_id, ` +
		alias + `.data_residency_region, ` + alias + `.event_id, ` + alias + `.event_type, ` +
		alias + `.payload_json::text, ` + alias + `.status, ` + alias + `.attempts, ` +
		alias + `.max_attempts, ` + alias + `.next_attempt_at, ` + alias + `.last_attempt_at, ` +
		`COALESCE(` + alias + `.response_status,0), COALESCE(` + alias + `.response_summary,''), ` +
		`COALESCE(` + alias + `.dlq_id::text,''), COALESCE(` + alias + `.correlation_id,''), ` +
		alias + `.created_at, ` + alias + `.updated_at, ` +
		alias + `.first_failed_at, ` + alias + `.deadline_at, ` +
		`COALESCE(` + alias + `.outcome_class,''), COALESCE(` + alias + `.parked_reason,''), ` +
		`COALESCE(` + alias + `.final_attempt_made,false), COALESCE(` + alias + `.consecutive_410,0), ` +
		`COALESCE(` + alias + `.payload_erased,false), ` + alias + `.payload_erased_at, ` +
		alias + `.retention_expires_at, COALESCE(` + alias + `.endpoint_version,1)`
}

func scanDelivery(s scanner) (*webhook.Delivery, error) {
	d := &webhook.Delivery{}
	var lastAttempt, firstFailed, deadline, erasedAt, retentionExpires *time.Time
	err := s.Scan(
		&d.DeliveryID, &d.SubscriptionID, &d.TenantID, &d.DataResidencyRegion,
		&d.EventID, &d.EventType, &d.PayloadJSON, &d.Status, &d.Attempts, &d.MaxAttempts,
		&d.NextAttemptAt, &lastAttempt, &d.ResponseStatus,
		&d.ResponseSummary, &d.DLQID, &d.CorrelationID, &d.CreatedAt, &d.UpdatedAt,
		&firstFailed, &deadline, &d.OutcomeClass, &d.ParkedReason,
		&d.FinalAttemptMade, &d.Consecutive410,
		&d.PayloadErased, &erasedAt, &retentionExpires, &d.EndpointVersion,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	d.LastAttemptAt = lastAttempt
	d.FirstFailedAt = firstFailed
	d.DeadlineAt = deadline
	d.PayloadErasedAt = erasedAt
	d.RetentionExpiresAt = retentionExpires
	return d, nil
}
