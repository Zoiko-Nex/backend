package idempotency

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// outcomeUnknownStore answers every lookup as a key left locked by an
// interrupted request.
type outcomeUnknownStore struct {
	*MemoryStore
	released int
}

func (s *outcomeUnknownStore) GetOrLock(context.Context, string, string, string) (*Entry, bool, error) {
	return nil, false, ErrOutcomeUnknown
}

func (s *outcomeUnknownStore) Release(context.Context, string, string) error {
	s.released++
	return nil
}

// A key whose request was interrupted is answered with its own error and is
// neither run again nor released: the interrupted request may have committed.
func TestMiddlewareAnswersAnInterruptedKeyAsOutcomeUnknown(t *testing.T) {
	store := &outcomeUnknownStore{MemoryStore: NewMemoryStore(time.Hour)}
	ran := false
	handler := Middleware(store, func(*http.Request) string { return "t1" },
		func(w http.ResponseWriter, _ *http.Request, status int, code, msg string) {
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "message": msg})
		})(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { ran = true }))

	req := httptest.NewRequest(http.MethodPost, "/v1/orders", strings.NewReader(`{"a":1}`))
	req.Header.Set("Idempotency-Key", "k1")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	var body map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if rec.Code != http.StatusConflict || body["code"] != "IDEMPOTENCY_OUTCOME_UNKNOWN" {
		t.Fatalf("got %d %v, want 409 IDEMPOTENCY_OUTCOME_UNKNOWN", rec.Code, body)
	}
	if ran {
		t.Fatal("the request was run again under a key whose outcome is unknown")
	}
	if store.released != 0 {
		t.Fatal("the key was released, which would let the next retry run the request again")
	}
}

type staleLockPruner struct {
	fakePruner
	gotBefore time.Time
	locks     []StaleLock
}

func (p *staleLockPruner) ListStaleLocks(_ context.Context, before time.Time, _ int) ([]StaleLock, error) {
	p.gotBefore = before
	return p.locks, nil
}

// Each sweep reports keys left locked longer than any request runs.
func TestSweeperReportsStaleLocks(t *testing.T) {
	p := &staleLockPruner{locks: []StaleLock{{TenantID: "t1", Key: "order-42"}}}
	var logs bytes.Buffer
	s := NewSweeper(p, 72*time.Hour, time.Hour, slog.New(slog.NewTextHandler(&logs, nil)))

	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	s.sweepOnce(context.Background(), now)

	if want := now.Add(-StaleLockAfter); !p.gotBefore.Equal(want) {
		t.Fatalf("stale cutoff = %v, want %v", p.gotBefore, want)
	}
	out := logs.String()
	for _, want := range []string{"level=ERROR", "severity=P1", "alert=" + StaleLockAlert, "idempotency_key=order-42", "tenant_id=t1", "count=1"} {
		if !strings.Contains(out, want) {
			t.Errorf("the stale-lock report lacks %q, so no P1 alert can match it:\n%s", want, out)
		}
	}
}

// A failing prune must not silence the stale-lock report.
func TestSweeperReportsStaleLocksWhenPruneFails(t *testing.T) {
	p := &staleLockPruner{fakePruner: fakePruner{err: errors.New("prune failed")},
		locks: []StaleLock{{TenantID: "t1", Key: "order-43"}}}
	var logs bytes.Buffer
	s := NewSweeper(p, 72*time.Hour, time.Hour, slog.New(slog.NewTextHandler(&logs, nil)))

	s.sweepOnce(context.Background(), time.Now())

	if out := logs.String(); !strings.Contains(out, "idempotency_key=order-43") || !strings.Contains(out, "severity=P1") {
		t.Fatalf("the stale lock was not reported after a failed prune:\n%s", out)
	}
}

// A failed stale-lock check is itself raised as P1: it leaves interrupted
// requests unreported.
func TestSweeperRaisesAFailedStaleLockCheck(t *testing.T) {
	p := &failingLister{}
	var logs bytes.Buffer
	s := NewSweeper(p, 72*time.Hour, time.Hour, slog.New(slog.NewTextHandler(&logs, nil)))

	s.sweepOnce(context.Background(), time.Now())

	if out := logs.String(); !strings.Contains(out, "level=ERROR") || !strings.Contains(out, "severity=P1") {
		t.Fatalf("a failed stale-lock check was not raised as P1:\n%s", out)
	}
}

type failingLister struct{ fakePruner }

func (failingLister) ListStaleLocks(context.Context, time.Time, int) ([]StaleLock, error) {
	return nil, errors.New("database unavailable")
}

// failingCompleteStore cannot record a response.
type failingCompleteStore struct {
	*MemoryStore
	released int
}

func (s *failingCompleteStore) Complete(context.Context, string, string, int, json.RawMessage) error {
	return errors.New("database unavailable")
}

func (s *failingCompleteStore) Release(ctx context.Context, tenantID, key string) error {
	s.released++
	return s.MemoryStore.Release(ctx, tenantID, key)
}

// A write that succeeded but whose response could not be recorded keeps its
// key: releasing it would let a retry with the same key run the write twice.
func TestMiddlewareKeepsTheLockWhenASuccessCannotBeRecorded(t *testing.T) {
	store := &failingCompleteStore{MemoryStore: NewMemoryStore(time.Hour)}
	runs := 0
	handler := Middleware(store, func(*http.Request) string { return "t1" },
		func(w http.ResponseWriter, _ *http.Request, status int, code, msg string) {
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "message": msg})
		})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		runs++
		w.WriteHeader(http.StatusCreated)
	}))

	send := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/orders", strings.NewReader(`{"a":1}`))
		req.Header.Set("Idempotency-Key", "k1")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	if rec := send(); rec.Code != http.StatusCreated {
		t.Fatalf("first request: %d", rec.Code)
	}
	retry := send()
	var body map[string]string
	_ = json.Unmarshal(retry.Body.Bytes(), &body)
	if runs != 1 || store.released != 0 {
		t.Fatalf("the write ran %d times and the key was released %d times; want once and never", runs, store.released)
	}
	if retry.Code != http.StatusConflict || body["code"] != "IDEMPOTENCY_IN_PROGRESS" {
		t.Fatalf("retry got %d %v, want 409 IDEMPOTENCY_IN_PROGRESS", retry.Code, body)
	}
}

// A client that disconnects after its request finished still has the response
// recorded, so its key is not stranded as LOCKED.
func TestMiddlewareRecordsTheResponseAfterTheClientDisconnects(t *testing.T) {
	store := ctxStore{NewMemoryStore(time.Hour)}
	ctx, cancel := context.WithCancel(context.Background())
	handler := Middleware(store, func(*http.Request) string { return "t1" },
		func(w http.ResponseWriter, _ *http.Request, status int, code, msg string) { w.WriteHeader(status) },
	)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		cancel() // the client goes away before the middleware records the response
	}))

	req := httptest.NewRequest(http.MethodPost, "/v1/orders", strings.NewReader(`{"a":1}`)).WithContext(ctx)
	req.Header.Set("Idempotency-Key", "k1")
	handler.ServeHTTP(httptest.NewRecorder(), req)

	entry, found, err := store.GetOrLock(context.Background(), "t1", "k1", Fingerprint(http.MethodPost, "/v1/orders", []byte(`{"a":1}`)))
	if err != nil || !found || entry.StatusCode != http.StatusCreated {
		t.Fatalf("the response was not recorded: %+v %v %v", entry, found, err)
	}
}

// ctxStore fails a cancelled call as a database driver does.
type ctxStore struct{ *MemoryStore }

func (s ctxStore) Complete(ctx context.Context, tenantID, key string, code int, result json.RawMessage) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.MemoryStore.Complete(ctx, tenantID, key, code, result)
}
