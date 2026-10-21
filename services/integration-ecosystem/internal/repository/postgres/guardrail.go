package postgres

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/integration-ecosystem/internal/domain/guardrail"
)

// GuardrailRepository backs the pre-dispatch guardrails (ZN-INT-IDD-001 §3,
// §9, §15). Every method is tenant-scoped by context.
type GuardrailRepository struct {
	pool *pgxpool.Pool
	tx   TxManager
	now  func() time.Time
}

// NewGuardrailRepository builds the repository over the given pool.
func NewGuardrailRepository(pool *pgxpool.Pool) *GuardrailRepository {
	return &GuardrailRepository{pool: pool, tx: NewTxManager(pool), now: time.Now}
}

// ownsConnector checks the connector belongs to the context tenant.
func (r *GuardrailRepository) ownsConnector(ctx context.Context, connectorID string) error {
	var exists bool
	if err := GetQueryer(ctx, r.pool).QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM integration.connectors
		                WHERE connector_id = $1::uuid AND tenant_id = $2::uuid)`,
		connectorID, GetTenantID(ctx)).Scan(&exists); err != nil {
		return fmt.Errorf("check connector: %w", err)
	}
	if !exists {
		return guardrail.ErrConnectorAbsent
	}
	return nil
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// ─── Test subscribers ────────────────────────────────────────────────────────

// TestSubscribers returns the test-subscriber view of the repository.
func (r *GuardrailRepository) TestSubscribers() guardrail.TestSubscriberRepository {
	return testSubscribers{r}
}

type testSubscribers struct{ r *GuardrailRepository }

// ErrTestSubscriberExists is a second registration of the same identifier.
var ErrTestSubscriberExists = errors.New("this identifier is already a registered test subscriber")

func (t testSubscribers) List(ctx context.Context, connectorID string) ([]guardrail.TestSubscriber, error) {
	rows, err := GetQueryer(ctx, t.r.pool).Query(ctx, `
		SELECT test_subscriber_id, connector_id, identifier_type, identifier_last4,
		       label, expires_at, created_at, created_by
		  FROM integration.connector_test_subscribers
		 WHERE tenant_id = $1::uuid AND connector_id = $2::uuid AND is_active
		   AND (expires_at IS NULL OR expires_at > NOW())
		 ORDER BY created_at`, GetTenantID(ctx), connectorID)
	if err != nil {
		return nil, fmt.Errorf("list test subscribers: %w", err)
	}
	defer rows.Close()
	out := make([]guardrail.TestSubscriber, 0)
	for rows.Next() {
		var s guardrail.TestSubscriber
		var idType string
		if err := rows.Scan(&s.TestSubscriberID, &s.ConnectorID, &idType, &s.Last4,
			&s.Label, &s.ExpiresAt, &s.CreatedAt, &s.CreatedBy); err != nil {
			return nil, err
		}
		s.IdentifierType = guardrail.IdentifierType(idType)
		out = append(out, s)
	}
	return out, rows.Err()
}

func (t testSubscribers) Add(ctx context.Context, connectorID, actor, label string,
	key guardrail.SubscriberKey, expiresAt *time.Time) (*guardrail.TestSubscriber, error) {
	if label == "" {
		return nil, guardrail.ErrLabelRequired
	}
	if err := t.r.ownsConnector(ctx, connectorID); err != nil {
		return nil, err
	}
	s := &guardrail.TestSubscriber{ConnectorID: connectorID, IdentifierType: key.Type,
		Last4: key.Last4, Label: label, ExpiresAt: expiresAt, CreatedBy: actor}
	err := GetQueryer(ctx, t.r.pool).QueryRow(ctx, `
		INSERT INTO integration.connector_test_subscribers
		    (tenant_id, connector_id, identifier_type, identifier_hmac, identifier_last4,
		     label, expires_at, created_by, updated_by, correlation_id)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $8, $9)
		RETURNING test_subscriber_id, created_at`,
		GetTenantID(ctx), connectorID, string(key.Type), key.HMAC, key.Last4,
		label, expiresAt, actor, nullIfEmpty(GetCorrelationID(ctx)),
	).Scan(&s.TestSubscriberID, &s.CreatedAt)
	if isUniqueViolation(err) {
		return nil, ErrTestSubscriberExists
	}
	if err != nil {
		return nil, fmt.Errorf("add test subscriber: %w", err)
	}
	return s, nil
}

// Remove soft-deletes: a test SIM that was once allowed is part of the record of
// what UAT touched.
func (t testSubscribers) Remove(ctx context.Context, connectorID, testSubscriberID, actor string) error {
	tag, err := GetQueryer(ctx, t.r.pool).Exec(ctx, `
		UPDATE integration.connector_test_subscribers
		   SET is_active = FALSE, deleted_at = NOW(), deleted_by = $4,
		       updated_at = NOW(), updated_by = $4, version = version + 1
		 WHERE tenant_id = $1::uuid AND connector_id = $2::uuid
		   AND test_subscriber_id = $3::uuid AND is_active`,
		GetTenantID(ctx), connectorID, testSubscriberID, actor)
	if err != nil {
		return fmt.Errorf("remove test subscriber: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return guardrail.ErrNotATestSubscriber
	}
	return nil
}

func (t testSubscribers) Registered(ctx context.Context, connectorID string, key guardrail.SubscriberKey) (bool, error) {
	var ok bool
	err := GetQueryer(ctx, t.r.pool).QueryRow(ctx, `
		SELECT EXISTS (
		    SELECT 1 FROM integration.connector_test_subscribers
		     WHERE tenant_id = $1::uuid AND connector_id = $2::uuid AND is_active
		       AND identifier_type = $3 AND identifier_hmac = $4
		       AND (expires_at IS NULL OR expires_at > NOW()))`,
		GetTenantID(ctx), connectorID, string(key.Type), key.HMAC).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("check test subscriber: %w", err)
	}
	return ok, nil
}

// ─── Rate policies ───────────────────────────────────────────────────────────

// RatePolicies returns the rate-policy view of the repository.
func (r *GuardrailRepository) RatePolicies() guardrail.RatePolicyRepository { return ratePolicies{r} }

type ratePolicies struct{ r *GuardrailRepository }

const ratePolicyColumns = `rate_policy_id, connector_id, policy_name, scope, applies_to, max_requests,
	       window_seconds, min_interval_seconds, source_reference, version, updated_at, updated_by`

func scanRatePolicy(row pgx.Row) (guardrail.RatePolicy, error) {
	var p guardrail.RatePolicy
	err := row.Scan(&p.RatePolicyID, &p.ConnectorID, &p.PolicyName, &p.Scope, &p.AppliesTo,
		&p.MaxRequests, &p.WindowSeconds, &p.MinIntervalSeconds, &p.SourceReference,
		&p.Version, &p.UpdatedAt, &p.UpdatedBy)
	return p, err
}

func (p ratePolicies) List(ctx context.Context, connectorID string) ([]guardrail.RatePolicy, error) {
	rows, err := GetQueryer(ctx, p.r.pool).Query(ctx, `
		SELECT `+ratePolicyColumns+`
		  FROM integration.connector_rate_policies
		 WHERE tenant_id = $1::uuid AND connector_id = $2::uuid AND is_active
		 ORDER BY policy_name`, GetTenantID(ctx), connectorID)
	if err != nil {
		return nil, fmt.Errorf("list rate policies: %w", err)
	}
	defer rows.Close()
	out := make([]guardrail.RatePolicy, 0)
	for rows.Next() {
		policy, err := scanRatePolicy(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, policy)
	}
	return out, rows.Err()
}

// Upsert replaces the active policy of the same name, keeping the old row as
// history (soft-deleted) so a changed limit can be traced.
func (p ratePolicies) Upsert(ctx context.Context, connectorID, actor string, policy guardrail.RatePolicy) (*guardrail.RatePolicy, error) {
	if err := policy.Validate(); err != nil {
		return nil, err
	}
	var out guardrail.RatePolicy
	err := p.r.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := p.r.ownsConnector(ctx, connectorID); err != nil {
			return err
		}
		db := GetQueryer(ctx, p.r.pool)
		var previousVersion int
		err := db.QueryRow(ctx, `
			UPDATE integration.connector_rate_policies
			   SET is_active = FALSE, deleted_at = NOW(), deleted_by = $4, updated_at = NOW(), updated_by = $4
			 WHERE tenant_id = $1::uuid AND connector_id = $2::uuid AND policy_name = $3 AND is_active
			RETURNING version`,
			GetTenantID(ctx), connectorID, policy.PolicyName, actor).Scan(&previousVersion)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("supersede rate policy: %w", err)
		}
		out, err = scanRatePolicy(db.QueryRow(ctx, `
			INSERT INTO integration.connector_rate_policies
			    (tenant_id, connector_id, policy_name, scope, applies_to, max_requests,
			     window_seconds, min_interval_seconds, source_reference, version,
			     created_by, updated_by, correlation_id)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11, $11, $12)
			RETURNING `+ratePolicyColumns,
			GetTenantID(ctx), connectorID, policy.PolicyName, policy.Scope, policy.AppliesTo,
			policy.MaxRequests, policy.WindowSeconds, policy.MinIntervalSeconds,
			policy.SourceReference, previousVersion+1, actor, nullIfEmpty(GetCorrelationID(ctx))))
		if err != nil {
			return fmt.Errorf("insert rate policy: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// Remove retires a policy and discards its usage: a removed limit has no budget
// to keep, and its rows would otherwise never be pruned.
func (p ratePolicies) Remove(ctx context.Context, connectorID, ratePolicyID, actor string) error {
	return p.r.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		db := GetQueryer(ctx, p.r.pool)
		var name string
		err := db.QueryRow(ctx, `
			UPDATE integration.connector_rate_policies
			   SET is_active = FALSE, deleted_at = NOW(), deleted_by = $4, updated_at = NOW(), updated_by = $4
			 WHERE tenant_id = $1::uuid AND connector_id = $2::uuid AND rate_policy_id = $3::uuid AND is_active
			RETURNING policy_name`,
			GetTenantID(ctx), connectorID, ratePolicyID, actor).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return guardrail.ErrPolicyNotFound
		}
		if err != nil {
			return fmt.Errorf("remove rate policy: %w", err)
		}
		_, err = db.Exec(ctx, `
			DELETE FROM integration.rate_policy_usage
			 WHERE tenant_id = $1::uuid AND connector_id = $2::uuid AND policy_name = $3`,
			GetTenantID(ctx), connectorID, name)
		return err
	})
}

// ─── Limiter ─────────────────────────────────────────────────────────────────

// Limiter returns the cross-replica rate limiter.
func (r *GuardrailRepository) Limiter() guardrail.Limiter { return limiter{r} }

type limiter struct{ r *GuardrailRepository }

// Reserve takes every reservation or none. Each bucket is serialised with a
// transaction-scoped advisory lock, so two replicas cannot both read "19 used"
// and both take the twentieth slot. Locks are taken in a stable order to avoid
// deadlock between calls touching the same buckets.
//
// All time is the database's clock_timestamp(), read after the lock is held:
// never the replica's clock (replicas drift) and never NOW() (the transaction
// start, which precedes the lock wait).
func (l limiter) Reserve(ctx context.Context, reservations []guardrail.Reservation) error {
	if len(reservations) == 0 {
		return nil
	}
	return l.r.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		db := GetQueryer(ctx, l.r.pool)
		for _, res := range sortedReservations(reservations) {
			p := res.Policy
			if _, err := db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
				reservationKey(res)); err != nil {
				return fmt.Errorf("lock rate bucket: %w", err)
			}

			// used: calls in the window. sinceNewestMs: milliseconds since the last
			// call. freeInMs: when the window next has room — the max_requests-th
			// newest call ageing out, which is right even after a limit is lowered.
			var used int
			var sinceNewestMs, freeInMs *float64
			if err := db.QueryRow(ctx, `
				WITH w AS (
				    SELECT used_at FROM integration.rate_policy_usage
				     WHERE tenant_id = $1::uuid AND connector_id = $2::uuid
				       AND policy_name = $3 AND bucket_key = $4
				       AND used_at > clock_timestamp() - make_interval(secs => $5)
				)
				SELECT (SELECT COUNT(*) FROM w),
				       (SELECT EXTRACT(EPOCH FROM clock_timestamp() - MAX(used_at)) * 1000 FROM w),
				       (SELECT EXTRACT(EPOCH FROM (used_at + make_interval(secs => $5)) - clock_timestamp()) * 1000
				          FROM w ORDER BY used_at DESC OFFSET $6 - 1 LIMIT 1)`,
				GetTenantID(ctx), p.ConnectorID, p.PolicyName, res.BucketKey, p.WindowSeconds, p.MaxRequests,
			).Scan(&used, &sinceNewestMs, &freeInMs); err != nil {
				return fmt.Errorf("count rate bucket: %w", err)
			}

			window := time.Duration(p.WindowSeconds) * time.Second
			if used >= p.MaxRequests {
				retry := time.Second
				if freeInMs != nil && *freeInMs > 0 {
					retry = time.Duration(*freeInMs * float64(time.Millisecond))
				}
				return &guardrail.Refusal{Policy: p, RetryAfter: retry,
					Reason: fmt.Sprintf("%d of %d calls used in the last %s", used, p.MaxRequests, window)}
			}
			if p.MinIntervalSeconds > 0 && sinceNewestMs != nil {
				gap := time.Duration(p.MinIntervalSeconds) * time.Second
				if since := time.Duration(*sinceNewestMs * float64(time.Millisecond)); since < gap {
					return &guardrail.Refusal{Policy: p, RetryAfter: gap - since,
						Reason: fmt.Sprintf("calls must be at least %s apart", gap)}
				}
			}

			if _, err := db.Exec(ctx, `
				INSERT INTO integration.rate_policy_usage
				    (tenant_id, connector_id, policy_name, bucket_key, correlation_id)
				VALUES ($1::uuid, $2::uuid, $3, $4, $5)`,
				GetTenantID(ctx), p.ConnectorID, p.PolicyName, res.BucketKey, nullIfEmpty(GetCorrelationID(ctx))); err != nil {
				return fmt.Errorf("record rate usage: %w", err)
			}
			// Prune the whole policy, not just this bucket: per-subscriber buckets
			// are often used once and would otherwise never be revisited. Expired
			// rows are read by nobody, so this needs no other bucket's lock.
			if _, err := db.Exec(ctx, `
				DELETE FROM integration.rate_policy_usage
				 WHERE tenant_id = $1::uuid AND connector_id = $2::uuid AND policy_name = $3
				   AND used_at <= clock_timestamp() - make_interval(secs => $4)`,
				GetTenantID(ctx), p.ConnectorID, p.PolicyName, p.WindowSeconds); err != nil {
				return fmt.Errorf("prune rate usage: %w", err)
			}
		}
		return nil
	})
}

func sortedReservations(in []guardrail.Reservation) []guardrail.Reservation {
	out := append([]guardrail.Reservation(nil), in...)
	sort.Slice(out, func(i, j int) bool { return reservationKey(out[i]) < reservationKey(out[j]) })
	return out
}

// reservationKey identifies a bucket: connector, policy name and bucket — the
// same identity the usage rows are keyed on, so a re-applied policy shares it.
func reservationKey(r guardrail.Reservation) string {
	return r.Policy.ConnectorID + ":" + r.Policy.PolicyName + ":" + r.BucketKey
}

// ─── Brand authorizations ────────────────────────────────────────────────────

// BrandAuthorizations returns the brand-authorization view of the repository.
func (r *GuardrailRepository) BrandAuthorizations() guardrail.BrandAuthorizationRepository {
	return brandAuthorizations{r}
}

type brandAuthorizations struct{ r *GuardrailRepository }

// ErrBrandAlreadyAuthorized is a second active authorization for one brand.
var ErrBrandAlreadyAuthorized = errors.New("this brand already holds an active authorization on this connector")

func (b brandAuthorizations) List(ctx context.Context, connectorID string) ([]guardrail.BrandAuthorization, error) {
	rows, err := GetQueryer(ctx, b.r.pool).Query(ctx, `
		SELECT brand_authorization_id, connector_id, brand_id, authorization_reference,
		       authorized_on, expires_on, created_at, created_by
		  FROM integration.connector_brand_authorizations
		 WHERE tenant_id = $1::uuid AND connector_id = $2::uuid AND is_active
		 ORDER BY created_at`, GetTenantID(ctx), connectorID)
	if err != nil {
		return nil, fmt.Errorf("list brand authorizations: %w", err)
	}
	defer rows.Close()
	out := make([]guardrail.BrandAuthorization, 0)
	for rows.Next() {
		var a guardrail.BrandAuthorization
		if err := rows.Scan(&a.BrandAuthorizationID, &a.ConnectorID, &a.BrandID, &a.AuthorizationReference,
			&a.AuthorizedOn, &a.ExpiresOn, &a.CreatedAt, &a.CreatedBy); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (b brandAuthorizations) Add(ctx context.Context, connectorID, actor string, a guardrail.BrandAuthorization) (*guardrail.BrandAuthorization, error) {
	if err := a.Validate(); err != nil {
		return nil, err
	}
	if err := b.r.ownsConnector(ctx, connectorID); err != nil {
		return nil, err
	}
	a.ConnectorID, a.CreatedBy = connectorID, actor
	err := GetQueryer(ctx, b.r.pool).QueryRow(ctx, `
		INSERT INTO integration.connector_brand_authorizations
		    (tenant_id, connector_id, brand_id, authorization_reference, authorized_on,
		     expires_on, created_by, updated_by, correlation_id)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $7, $8)
		RETURNING brand_authorization_id, created_at`,
		GetTenantID(ctx), connectorID, a.BrandID, a.AuthorizationReference, a.AuthorizedOn,
		a.ExpiresOn, actor, nullIfEmpty(GetCorrelationID(ctx)),
	).Scan(&a.BrandAuthorizationID, &a.CreatedAt)
	if isUniqueViolation(err) {
		return nil, ErrBrandAlreadyAuthorized
	}
	if err != nil {
		return nil, fmt.Errorf("add brand authorization: %w", err)
	}
	return &a, nil
}

func (b brandAuthorizations) Revoke(ctx context.Context, connectorID, brandAuthorizationID, actor string) error {
	tag, err := GetQueryer(ctx, b.r.pool).Exec(ctx, `
		UPDATE integration.connector_brand_authorizations
		   SET is_active = FALSE, deleted_at = NOW(), deleted_by = $4, updated_at = NOW(), updated_by = $4
		 WHERE tenant_id = $1::uuid AND connector_id = $2::uuid
		   AND brand_authorization_id = $3::uuid AND is_active`,
		GetTenantID(ctx), connectorID, brandAuthorizationID, actor)
	if err != nil {
		return fmt.Errorf("revoke brand authorization: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return guardrail.ErrBrandNotAuthorized
	}
	return nil
}

func (b brandAuthorizations) Authorized(ctx context.Context, connectorID, brandID string, on time.Time) (bool, error) {
	var ok bool
	err := GetQueryer(ctx, b.r.pool).QueryRow(ctx, `
		SELECT EXISTS (
		    SELECT 1 FROM integration.connector_brand_authorizations
		     WHERE tenant_id = $1::uuid AND connector_id = $2::uuid AND brand_id = $3::uuid
		       AND is_active AND authorized_on <= $4::date
		       AND (expires_on IS NULL OR expires_on >= $4::date))`,
		GetTenantID(ctx), connectorID, brandID, on).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("check brand authorization: %w", err)
	}
	return ok, nil
}
