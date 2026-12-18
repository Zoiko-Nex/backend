package invocation

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/integration-ecosystem/internal/domain/connector"
	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
)

// keyHarness is a gateway in front of a counting provider, with the connector
// row real so the idempotency claims can refer to it.
type keyHarness struct {
	pool  *pgxpool.Pool
	conn  *connector.Connector
	ctx   context.Context
	hits  atomic.Int32
	srv   *httptest.Server
	opts  Options
	ready chan struct{} // when set, the provider waits on it before answering
}

func newKeyHarness(t *testing.T) *keyHarness {
	t.Helper()
	dsn := os.Getenv("INTEGRATION_TEST_DSN")
	if dsn == "" {
		t.Skip("INTEGRATION_TEST_DSN not set; skipping database test")
	}
	bg := context.Background()
	pool, err := pgxpool.New(bg, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	h := &keyHarness{pool: pool}
	h.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		h.hits.Add(1)
		if h.ready != nil {
			<-h.ready
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(h.srv.Close)

	h.conn = activeConnector(h.srv.URL)
	h.conn.ConnectorID, h.conn.TenantID = uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(bg, `INSERT INTO integration.connectors
	    (connector_id, tenant_id, connector_name, connector_type, provider_name, status, auth_type, vault_credential_path, scope_type)
	    VALUES ($1, $2, 'keys', 'TAX_PROVIDER', 'suretax', 'ACTIVE', 'API_KEY', 'p', 'PARTNER')`,
		h.conn.ConnectorID, h.conn.TenantID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(bg, `DELETE FROM integration.invocation_idempotency_keys WHERE connector_id = $1`, h.conn.ConnectorID)
		_, _ = pool.Exec(bg, `DELETE FROM integration.connectors WHERE connector_id = $1`, h.conn.ConnectorID)
	})
	h.ctx = context.WithValue(bg, postgres.TenantIDKey, h.conn.TenantID)
	h.opts = Options{Keys: postgres.NewInvocationKeyStore(pool)}
	return h
}

func (h *keyHarness) gateway(conn *connector.Connector) Usecase {
	return NewUsecase(&fakeConnectorRepo{conn: conn}, &fakeOperationRepo{op: certifiedOp(false)}, &fakeLedger{},
		&fakeResolver{cred: &domcred.Credential{Value: "sk_test_123"}}, &fakeDLQ{}, NewRateLimiter(), &http.Client{},
		slog.New(slog.NewTextHandler(io.Discard, nil)), h.opts, uuid.NewString)
}

func (h *keyHarness) invoke(uc Usecase, key, body string) (*Result, error) {
	return uc.Invoke(h.ctx, Request{ConnectorID: h.conn.ConnectorID, Operation: "calculate_tax", Body: []byte(body), IdempotencyKey: key})
}

// The console keeps one Idempotency-Key per logical call. A retry after a lost
// answer must replay the first call, never send a second write.
func TestInvokeRetriedWithTheSameKeyReachesTheProviderOnce(t *testing.T) {
	h := newKeyHarness(t)
	uc := h.gateway(h.conn)
	key := uuid.NewString()
	first, err := h.invoke(uc, key, `{"amount":"1.00"}`)
	if err != nil {
		t.Fatal(err)
	}
	second, err := h.invoke(uc, key, `{"amount":"1.00"}`)
	if err != nil {
		t.Fatal(err)
	}
	if got := h.hits.Load(); got != 1 {
		t.Fatalf("provider reached %d times for one key", got)
	}
	if second.InvocationID != first.InvocationID || second.Outcome != first.Outcome {
		t.Errorf("replay %+v differs from the original %+v", second, first)
	}
	if !second.Replayed || first.Replayed {
		t.Errorf("replayed flags: first %v, second %v", first.Replayed, second.Replayed)
	}

	// The same key for a different request is refused, not answered with the
	// first call's result, and nothing is sent.
	if _, err := h.invoke(uc, key, `{"amount":"2.00"}`); !errors.Is(err, ErrIdempotencyKeyReused) {
		t.Errorf("reused key: %v", err)
	}
	if got := h.hits.Load(); got != 1 {
		t.Fatalf("provider reached %d times", got)
	}
}

// A failed write is replayed too: re-running OUTCOME_UNKNOWN is the double
// activation this exists to stop.
func TestInvokeReplaysAFailureWithoutResending(t *testing.T) {
	h := newKeyHarness(t)
	h.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		h.hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	})
	uc := h.gateway(h.conn)
	key := uuid.NewString()
	first, _ := h.invoke(uc, key, `{}`)
	second, _ := h.invoke(uc, key, `{}`)
	if h.hits.Load() != 1 {
		t.Fatalf("provider reached %d times", h.hits.Load())
	}
	if first == nil || second == nil || second.Outcome != first.Outcome || second.Status != first.Status || !second.Replayed {
		t.Fatalf("replay %+v of %+v", second, first)
	}
}

// Nothing sent, nothing to replay: a refused call frees its key, so a retry
// after the operator fixes the cause runs.
func TestInvokeRefusedBeforeSendingFreesTheKey(t *testing.T) {
	h := newKeyHarness(t)
	suspended := *h.conn
	suspended.Status = connector.StatusSuspended
	key := uuid.NewString()
	if _, err := h.invoke(h.gateway(&suspended), key, `{}`); !errors.Is(err, ErrConnectorInactive) {
		t.Fatalf("suspended connector: %v", err)
	}
	if _, err := h.invoke(h.gateway(h.conn), key, `{}`); err != nil {
		t.Fatal(err)
	}
	if h.hits.Load() != 1 {
		t.Fatalf("provider reached %d times after the refusal freed the key", h.hits.Load())
	}
}

// Two replicas receiving the same retry at once: one call reaches the provider;
// the other is told it is in progress.
func TestInvokeConcurrentRequestsWithOneKeySendOnce(t *testing.T) {
	h := newKeyHarness(t)
	h.ready = make(chan struct{})
	key := uuid.NewString()
	first := make(chan error, 1)
	go func() {
		_, err := h.invoke(h.gateway(h.conn), key, `{}`)
		first <- err
	}()
	for h.hits.Load() == 0 {
		runtime.Gosched()
	}
	if _, err := h.invoke(h.gateway(h.conn), key, `{}`); !errors.Is(err, ErrIdempotencyInProgress) {
		t.Errorf("second request while the first is in flight: %v", err)
	}
	close(h.ready)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if h.hits.Load() != 1 {
		t.Fatalf("provider reached %d times", h.hits.Load())
	}
}

// A claim left IN_FLIGHT by a process that stopped mid-call is answered
// "outcome unknown" once no request could still hold it, and "in progress"
// before that. Either way nothing is sent and the claim is kept: the first
// request may have reached the provider.
func TestInvokeStaleClaimIsOutcomeUnknownAndNeverResent(t *testing.T) {
	h := newKeyHarness(t)
	uc := h.gateway(h.conn)
	body := `{"amount":"1.00"}`
	fingerprint := requestFingerprint(Request{Operation: "calculate_tax", Body: []byte(body)})

	claim := func(key string, age time.Duration) {
		t.Helper()
		if _, err := h.pool.Exec(h.ctx, `
			INSERT INTO integration.invocation_idempotency_keys
			    (tenant_id, connector_id, idempotency_key, request_fingerprint, state, created_at)
			VALUES ($1, $2, $3, $4, 'IN_FLIGHT', NOW() - make_interval(secs => $5))`,
			h.conn.TenantID, h.conn.ConnectorID, key, fingerprint, age.Seconds()); err != nil {
			t.Fatal(err)
		}
	}

	fresh, stale := uuid.NewString(), uuid.NewString()
	claim(fresh, time.Minute)
	claim(stale, time.Hour)

	if _, err := h.invoke(uc, fresh, body); !errors.Is(err, ErrIdempotencyInProgress) {
		t.Errorf("a claim its request may still hold: %v, want ErrIdempotencyInProgress", err)
	}
	if _, err := h.invoke(uc, stale, body); !errors.Is(err, ErrIdempotencyOutcomeUnknown) {
		t.Errorf("a claim left by a stopped process: %v, want ErrIdempotencyOutcomeUnknown", err)
	}
	if got := h.hits.Load(); got != 0 {
		t.Fatalf("an unsettled claim's request was sent again: %d calls", got)
	}
	var state string
	if err := h.pool.QueryRow(h.ctx, `SELECT state FROM integration.invocation_idempotency_keys
		WHERE tenant_id = $1 AND connector_id = $2 AND idempotency_key = $3`,
		h.conn.TenantID, h.conn.ConnectorID, stale).Scan(&state); err != nil || state != "IN_FLIGHT" {
		t.Fatalf("the stale claim must stay IN_FLIGHT for reconciliation: %q %v", state, err)
	}
}
