//go:build integration

package postgres

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zoiko/zoikonex/packages/platform/idempotency"
)

// Interrupted requests, end to end through the platform middleware and sweeper
// against this service's PostgreSQL store:
//   - a key left LOCKED past idempotency.StaleLockAfter answers 409
//     IDEMPOTENCY_OUTCOME_UNKNOWN, and one still within it answers 409
//     IDEMPOTENCY_IN_PROGRESS — never "outcome unknown";
//   - neither runs the request again, releases the key or replays a response;
//   - the sweeper raises the stale key as P1 and leaves it LOCKED;
//   - a failed stale-lock query is itself raised as P1.
func TestIntegrationIdempotencyRecovery(t *testing.T) {
	pool := recoveryPool(t)
	ctx := context.Background()
	store := NewIdempotencyStore(pool)
	tenant := uuid.NewString()
	body := []byte(`{"amount_minor_units":100}`)
	fp := idempotency.Fingerprint(http.MethodPost, "/v1/things", body)
	stale, active := "stale-"+uuid.NewString(), "active-"+uuid.NewString()
	for key, age := range map[string]time.Duration{stale: idempotency.StaleLockAfter + time.Minute, active: time.Minute} {
		if _, err := pool.Exec(ctx,
			`INSERT INTO ordering.idempotency_keys (tenant_id, idempotency_key, fingerprint, status, created_at)
			 VALUES ($1::uuid, $2, $3, 'LOCKED', now() - make_interval(secs => $4))`,
			tenant, key, fp, age.Seconds()); err != nil {
			t.Fatal(err)
		}
	}
	type row struct {
		status    string
		createdAt time.Time
		hasResult bool
	}
	read := func(key string) row {
		var r row
		if err := pool.QueryRow(ctx,
			`SELECT status, created_at, result IS NOT NULL FROM ordering.idempotency_keys
			 WHERE tenant_id = $1::uuid AND idempotency_key = $2`, tenant, key).
			Scan(&r.status, &r.createdAt, &r.hasResult); err != nil {
			t.Fatalf("read %s: %v", key, err)
		}
		return r
	}
	before := map[string]row{stale: read(stale), active: read(active)}

	runs := 0
	handler := idempotency.Middleware(store, func(*http.Request) string { return tenant },
		func(w http.ResponseWriter, _ *http.Request, status int, code, msg string) {
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "message": msg})
		})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		runs++
		w.WriteHeader(http.StatusCreated)
	}))
	send := func(key string) (int, string) {
		req := httptest.NewRequest(http.MethodPost, "/v1/things", bytes.NewReader(body))
		req.Header.Set("Idempotency-Key", key)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		var env map[string]string
		_ = json.Unmarshal(rec.Body.Bytes(), &env)
		return rec.Code, env["code"]
	}

	if code, errCode := send(stale); code != http.StatusConflict || errCode != "IDEMPOTENCY_OUTCOME_UNKNOWN" {
		t.Errorf("stale key: %d %s, want 409 IDEMPOTENCY_OUTCOME_UNKNOWN", code, errCode)
	}
	if code, errCode := send(active); code != http.StatusConflict || errCode != "IDEMPOTENCY_IN_PROGRESS" {
		t.Errorf("active key: %d %s, want 409 IDEMPOTENCY_IN_PROGRESS", code, errCode)
	}
	if runs != 0 {
		t.Fatalf("the request ran %d times under a locked key; an ambiguous write must never run again", runs)
	}

	// The sweeper raises the stale key as P1, not the active one.
	logs := sweepFor(t, store)
	if !strings.Contains(logs, "idempotency_key="+stale) || !strings.Contains(logs, "severity=P1") ||
		!strings.Contains(logs, "alert="+idempotency.StaleLockAlert) {
		t.Errorf("the sweeper did not raise the stale key as P1:\n%s", logs)
	}
	if strings.Contains(logs, active) {
		t.Errorf("the sweeper reported a key a running request may still hold:\n%s", logs)
	}

	// Nothing released, completed or replayed either key.
	for key, was := range before {
		if now := read(key); now != was {
			t.Errorf("key %s changed from %+v to %+v; it must stay LOCKED until reconciled", key, was, now)
		}
	}

	// A failed stale-lock query is raised, not swallowed.
	closed, err := pgxpool.New(ctx, pool.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	closed.Close()
	broken := NewIdempotencyStore(closed)
	if _, err := broken.ListStaleLocks(ctx, time.Now(), 10); err == nil {
		t.Fatal("ListStaleLocks on a closed pool returned no error")
	}
	if logs := sweepFor(t, broken); !strings.Contains(logs, "stale-lock check failed") || !strings.Contains(logs, "severity=P1") {
		t.Errorf("a failed stale-lock query was not raised as P1:\n%s", logs)
	}
}

// sweepFor runs a sweeper over the store for a few sweeps and returns its log.
func sweepFor(t *testing.T, store *IdempotencyStore) string {
	t.Helper()
	var mu sync.Mutex
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(lockedWriter{&mu, &buf}, nil))
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	idempotency.NewSweeper(store, 72*time.Hour, 50*time.Millisecond, logger).Run(ctx)
	mu.Lock()
	defer mu.Unlock()
	return buf.String()
}

type lockedWriter struct {
	mu  *sync.Mutex
	buf *bytes.Buffer
}

func (w lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func recoveryPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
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
}
