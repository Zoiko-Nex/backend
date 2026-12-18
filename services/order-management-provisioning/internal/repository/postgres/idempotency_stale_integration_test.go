//go:build integration

package postgres

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zoiko/zoikonex/packages/platform/idempotency"
)

// A key left LOCKED by a request whose process stopped is answered "outcome
// unknown" once no request could still hold it, and "in progress" before that.
// It is listed for reconciliation and never released: the request may have
// committed its effect, and running it again could apply it twice.
func TestIntegrationIdempotencyStaleLockIsOutcomeUnknown(t *testing.T) {
	pool := func() *pgxpool.Pool {
		dsn := os.Getenv("OMP_INTEGRATION_DSN")
		if dsn == "" {
			t.Skip("OMP_INTEGRATION_DSN not set")
		}
		p, err := pgxpool.New(context.Background(), dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.Close)
		return p
	}()
	ctx := context.Background()
	store := NewIdempotencyStore(pool)
	tenant := uuid.NewString()
	stale, fresh := "stale-"+uuid.NewString(), "fresh-"+uuid.NewString()
	for key, age := range map[string]time.Duration{stale: time.Hour, fresh: time.Minute} {
		if _, err := pool.Exec(ctx,
			`INSERT INTO ordering.idempotency_keys (tenant_id, idempotency_key, fingerprint, status, created_at)
			 VALUES ($1::uuid, $2, 'fp', 'LOCKED', now() - make_interval(secs => $3))`,
			tenant, key, age.Seconds()); err != nil {
			t.Fatal(err)
		}
	}

	if _, _, err := store.GetOrLock(ctx, tenant, fresh, "fp"); !errors.Is(err, idempotency.ErrLockConflict) {
		t.Errorf("a lock its request may still hold: %v, want ErrLockConflict", err)
	}
	if _, _, err := store.GetOrLock(ctx, tenant, stale, "fp"); !errors.Is(err, idempotency.ErrOutcomeUnknown) {
		t.Errorf("a lock left by a stopped process: %v, want ErrOutcomeUnknown", err)
	}
	if _, _, err := store.GetOrLock(ctx, tenant, stale, "other"); !errors.Is(err, idempotency.ErrFingerprintMismatch) {
		t.Errorf("a different request under a stale key: %v, want ErrFingerprintMismatch", err)
	}

	locks, err := store.ListStaleLocks(ctx, time.Now().Add(-idempotency.StaleLockAfter), 100000)
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]bool{}
	for _, l := range locks {
		if l.TenantID == tenant {
			listed[l.Key] = true
		}
	}
	if !listed[stale] || listed[fresh] {
		t.Fatalf("stale locks listed %v; want only %s", listed, stale)
	}

	var status string
	if err := pool.QueryRow(ctx,
		`SELECT status FROM ordering.idempotency_keys WHERE tenant_id = $1::uuid AND idempotency_key = $2`,
		tenant, stale).Scan(&status); err != nil || status != "LOCKED" {
		t.Fatalf("the stale key must stay LOCKED: %q %v", status, err)
	}
}
