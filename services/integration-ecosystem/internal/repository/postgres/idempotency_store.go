package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zoiko/zoikonex/packages/platform/idempotency"
)

// IdempotencyStore is the Postgres implementation of idempotency.Store for the
// integration estate (INT-API-009..013).
//
// It replaces the local exists/set store, which recorded only that a key had
// been seen. That could not answer a retry with the prior outcome (INT-API-010),
// could not tell a legitimate replay from a key reused with a different payload
// (INT-API-011), and burned the key before the handler ran — so a request that
// failed could never be retried with the same key at all.
//
// The shape is deliberately identical to payments.idempotency_keys: a provider
// call is idempotent on both sides of the boundary or on neither.
type IdempotencyStore struct {
	pool *pgxpool.Pool
}

// NewIdempotencyStore builds a Postgres idempotency store over the given pool.
func NewIdempotencyStore(pool *pgxpool.Pool) *IdempotencyStore {
	return &IdempotencyStore{pool: pool}
}

// GetOrLock atomically either finds a prior entry or inserts a LOCKED row.
// rowsAffected==1 means we inserted (own the lock, proceed); ==0 means it existed.
func (s *IdempotencyStore) GetOrLock(ctx context.Context, tenantID, key, fingerprint string) (*idempotency.Entry, bool, error) {
	tenantID = normalizeTenant(tenantID)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	ct, err := tx.Exec(ctx,
		`INSERT INTO integration.idempotency_keys (tenant_id, idempotency_key, fingerprint, status)
		 VALUES ($1::uuid, $2, $3, 'LOCKED')
		 ON CONFLICT (tenant_id, idempotency_key) DO NOTHING`,
		tenantID, key, fingerprint,
	)
	if err != nil {
		return nil, false, err
	}
	if ct.RowsAffected() == 1 {
		if err := tx.Commit(ctx); err != nil {
			return nil, false, err
		}
		return nil, false, nil
	}

	var (
		status     string
		storedFP   string
		statusCode int
		result     []byte
		stale      bool
	)
	err = tx.QueryRow(ctx,
		`SELECT status, fingerprint, status_code, result,
		        created_at < now() - make_interval(secs => $3)
		 FROM integration.idempotency_keys
		 WHERE tenant_id = $1::uuid AND idempotency_key = $2`,
		tenantID, key, idempotency.StaleLockAfter.Seconds(),
	).Scan(&status, &storedFP, &statusCode, &result, &stale)
	if err != nil {
		return nil, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, false, err
	}

	// INT-API-011: a different fingerprint under the same key is a conflict and
	// is reported as one. It is never answered with the stored outcome.
	if storedFP != fingerprint {
		return nil, false, idempotency.ErrFingerprintMismatch
	}
	switch status {
	case string(idempotency.StatusCompleted):
		return &idempotency.Entry{
			Key:         key,
			ServiceID:   tenantID,
			Status:      idempotency.StatusCompleted,
			Fingerprint: storedFP,
			StatusCode:  statusCode,
			ResultJSON:  json.RawMessage(result),
		}, true, nil
	case string(idempotency.StatusLocked):
		// Locked longer than any request runs: its process stopped before
		// recording the response, and whether the effect committed is unknown.
		// Not released and not run again (P1-4); the sweeper reports it.
		if stale {
			return nil, false, idempotency.ErrOutcomeUnknown
		}
		return nil, false, idempotency.ErrLockConflict
	default:
		return nil, false, errors.New("idempotency: unknown status " + status)
	}
}

// Complete records the outcome INT-API-010 requires a replay to be answered with.
func (s *IdempotencyStore) Complete(ctx context.Context, tenantID, key string, statusCode int, result json.RawMessage) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE integration.idempotency_keys
		 SET status = 'COMPLETED', status_code = $3, result = $4, completed_at = now()
		 WHERE tenant_id = $1::uuid AND idempotency_key = $2`,
		normalizeTenant(tenantID), key, statusCode, []byte(result),
	)
	return err
}

// Release deletes a lock row so a failed request can be retried with the same key.
func (s *IdempotencyStore) Release(ctx context.Context, tenantID, key string) error {
	_, err := s.pool.Exec(ctx,
		`DELETE FROM integration.idempotency_keys
		 WHERE tenant_id = $1::uuid AND idempotency_key = $2 AND status = 'LOCKED'`,
		normalizeTenant(tenantID), key,
	)
	return err
}

// IsProcessed reports whether an inbound event id has already been consumed.
func (s *IdempotencyStore) IsProcessed(ctx context.Context, serviceID, eventID string) (bool, error) {
	var exists bool
	err := s.pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM integration.idempotency_keys WHERE idempotency_key = $1)`,
		"evt:"+serviceID+":"+eventID,
	).Scan(&exists)
	return exists, err
}

// MarkProcessed records an inbound event id as consumed.
func (s *IdempotencyStore) MarkProcessed(ctx context.Context, serviceID, eventID string) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO integration.idempotency_keys (tenant_id, idempotency_key, fingerprint, status, status_code)
		 VALUES ('00000000-0000-0000-0000-000000000000'::uuid, $1, 'event', 'COMPLETED', 200)
		 ON CONFLICT DO NOTHING`,
		"evt:"+serviceID+":"+eventID,
	)
	return err
}

// DeleteExpiredBefore prunes COMPLETED keys created before cutoff (INT-API-013
// retention). LOCKED rows are left alone — an in-flight call still owns them.
func (s *IdempotencyStore) DeleteExpiredBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	ct, err := s.pool.Exec(ctx,
		`DELETE FROM integration.idempotency_keys
		 WHERE status = 'COMPLETED' AND created_at < $1`,
		cutoff,
	)
	if err != nil {
		return 0, err
	}
	return ct.RowsAffected(), nil
}

// normalizeTenant keeps an unresolved tenant out of a real tenant's key space.
// The middleware is mounted inside the auth chain so this should never fire; if
// it ever does, the zero UUID is a bucket of its own rather than a collision.
func normalizeTenant(tenantID string) string {
	if tenantID == "" {
		return "00000000-0000-0000-0000-000000000000"
	}
	return tenantID
}

var (
	_ idempotency.Store  = (*IdempotencyStore)(nil)
	_ idempotency.Pruner = (*IdempotencyStore)(nil)
)

// ListStaleLocks returns keys still LOCKED since before lockedBefore: requests
// interrupted between taking the lock and recording the response
// (idempotency.StaleLockLister). They are reported, never released.
func (s *IdempotencyStore) ListStaleLocks(ctx context.Context, lockedBefore time.Time, limit int) ([]idempotency.StaleLock, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT tenant_id::text, idempotency_key, created_at
		 FROM integration.idempotency_keys
		 WHERE status = 'LOCKED' AND created_at < $1
		 ORDER BY created_at
		 LIMIT $2`,
		lockedBefore, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []idempotency.StaleLock
	for rows.Next() {
		var l idempotency.StaleLock
		if err := rows.Scan(&l.TenantID, &l.Key, &l.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}
