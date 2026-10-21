package http

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/idempotency"

	"zoikonex/integration-ecosystem/internal/config"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
)

// TestIdempotencyIsMountedInsideAuth is a regression test on where the
// middleware sits in the chain, not on what it does.
//
// It previously wrapped the outermost handler, so it ran before AuthMiddleware
// had established a tenant. Every key was therefore recorded under the empty
// tenant, and an unauthenticated caller could consume a key that a real tenant
// would later be refused for.
//
// The assertion is that a request rejected by auth leaves the key untouched:
// afterwards GetOrLock must still be able to acquire the lock.
func TestIdempotencyIsMountedInsideAuth(t *testing.T) {
	store := idempotency.NewMemoryStore(time.Hour)

	srv := NewHTTPServer(
		config.Config{HTTPAddr: ":0"},
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		&HTTPHandler{},
		nil, // never reached: a request with no Authorization header is refused first
		store,
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }),
	)

	req := httptest.NewRequest(http.MethodPost, "/v1/connectors/conn_1/invoke",
		strings.NewReader(`{"body":"x"}`))
	req.Header.Set("Idempotency-Key", "key-from-an-anonymous-caller")
	rec := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("want 401 for a request with no Authorization header, got %d", rec.Code)
	}

	_, found, err := store.GetOrLock(context.Background(), "tenant-a",
		"key-from-an-anonymous-caller", "some-fingerprint")
	if err != nil {
		t.Fatalf("the rejected request consumed the key: %v", err)
	}
	if found {
		t.Fatal("the rejected request recorded an outcome for the key")
	}
}

// TestIdempotencyKeysAreScopedPerTenant covers the collision the mounting bug
// produced: with no tenant on the context every key landed in one bucket, so
// one tenant's key answered another tenant's request.
func TestIdempotencyKeysAreScopedPerTenant(t *testing.T) {
	store := idempotency.NewMemoryStore(time.Hour)
	chain := tenantScopedIdempotency(store)

	first := callWithTenant(chain, "11111111-1111-1111-1111-111111111111", "shared-key", `{"a":1}`)
	if first.Code != http.StatusOK {
		t.Fatalf("tenant A: want 200, got %d", first.Code)
	}

	second := callWithTenant(chain, "22222222-2222-2222-2222-222222222222", "shared-key", `{"a":1}`)
	if second.Code != http.StatusOK {
		t.Fatalf("tenant B reusing tenant A's key: want 200, got %d — keys are not tenant-scoped", second.Code)
	}
	if second.Header().Get("Idempotent-Replay") == "true" {
		t.Fatal("tenant B was answered with tenant A's recorded outcome")
	}
}

// TestIdempotentReplayReturnsRecordedOutcome is INT-API-010: a retry gets the
// prior outcome rather than the 409 the previous store had no choice but to
// return, and the handler does not run twice.
func TestIdempotentReplayReturnsRecordedOutcome(t *testing.T) {
	store := idempotency.NewMemoryStore(time.Hour)
	calls := 0
	chain := tenantScopedIdempotencyWith(store, func(w http.ResponseWriter, r *http.Request) {
		calls++
		respond(w, http.StatusOK, map[string]string{"outcome": "authorized"})
	})

	tenant := "33333333-3333-3333-3333-333333333333"
	first := callWithTenant(chain, tenant, "retry-key", `{"amount":100}`)
	second := callWithTenant(chain, tenant, "retry-key", `{"amount":100}`)

	if calls != 1 {
		t.Fatalf("handler ran %d times; a replay must not re-execute the effect", calls)
	}
	if second.Code != first.Code {
		t.Fatalf("replay status %d does not match the recorded outcome %d", second.Code, first.Code)
	}
	if !strings.Contains(second.Body.String(), "authorized") {
		t.Fatalf("replay did not return the recorded outcome: %s", second.Body.String())
	}
	if second.Header().Get("Idempotent-Replay") != "true" {
		t.Fatal("replay was not marked as one")
	}
}

// TestIdempotencyKeyReuseWithDifferentBodyIsRejected is INT-API-011: never a
// legitimate replay.
func TestIdempotencyKeyReuseWithDifferentBodyIsRejected(t *testing.T) {
	store := idempotency.NewMemoryStore(time.Hour)
	chain := tenantScopedIdempotency(store)

	tenant := "44444444-4444-4444-4444-444444444444"
	callWithTenant(chain, tenant, "conflict-key", `{"amount":100}`)
	res := callWithTenant(chain, tenant, "conflict-key", `{"amount":999}`)

	if res.Code != http.StatusUnprocessableEntity {
		t.Fatalf("want 422 for a key reused with a different payload, got %d", res.Code)
	}
}

// TestFailedRequestReleasesTheKey covers the case the previous store could not:
// it recorded the key before the handler ran and never rolled back, so a request
// that failed could never be retried with the same key.
func TestFailedRequestReleasesTheKey(t *testing.T) {
	store := idempotency.NewMemoryStore(time.Hour)
	fail := true
	chain := tenantScopedIdempotencyWith(store, func(w http.ResponseWriter, r *http.Request) {
		if fail {
			respond(w, http.StatusBadGateway, map[string]string{"error": "provider unreachable"})
			return
		}
		respond(w, http.StatusOK, map[string]string{"outcome": "authorized"})
	})

	tenant := "55555555-5555-5555-5555-555555555555"
	if got := callWithTenant(chain, tenant, "retryable-key", `{"a":1}`).Code; got != http.StatusBadGateway {
		t.Fatalf("want 502 on the first attempt, got %d", got)
	}

	fail = false
	retry := callWithTenant(chain, tenant, "retryable-key", `{"a":1}`)
	if retry.Code != http.StatusOK {
		t.Fatalf("the failed attempt burned the key: retry got %d", retry.Code)
	}
}

// ─── helpers ─────────────────────────────────────────────────────────────────

// tenantScopedIdempotency mirrors how server.go mounts the middleware: the
// tenant is already on the context by the time it runs.
func tenantScopedIdempotency(store idempotency.Store) http.Handler {
	return tenantScopedIdempotencyWith(store, func(w http.ResponseWriter, r *http.Request) {
		respond(w, http.StatusOK, map[string]string{"outcome": "ok"})
	})
}

func tenantScopedIdempotencyWith(store idempotency.Store, h http.HandlerFunc) http.Handler {
	mw := idempotency.Middleware(store, func(r *http.Request) string {
		return getTenantIDFromCtx(r.Context())
	}, respondHTTPError)
	return mw(h)
}

func callWithTenant(h http.Handler, tenantID, key, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/v1/connectors/conn_1/invoke", strings.NewReader(body))
	req.Header.Set("Idempotency-Key", key)
	req = req.WithContext(context.WithValue(req.Context(), postgres.TenantIDKey, tenantID))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// A retried registration, endpoint creation or activation request must replay,
// not repeat: a second DRAFT connector, a second rotation that kills the URL
// MVNOC holds, or a second activation request. The middleware refusing a
// request without a key is the observable proof it is mounted.
func TestCreatesThatMustNotRepeatRequireAnIdempotencyKey(t *testing.T) {
	t.Setenv("ALLOW_DEV_JWT", "true")
	verifier, err := NewJWTVerifier("")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	token, err := verifier.SignToken(JWTClaims{
		Sub: "ops@example.test", TenantID: "11111111-1111-1111-1111-111111111111",
		BrandID: "22222222-2222-2222-2222-222222222222",
		Iat:     now.Unix(), Nbf: now.Unix(), Exp: now.Add(time.Minute).Unix(),
		Roles: []string{"role_platform_admin"},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := NewHTTPServer(config.Config{HTTPAddr: ":0"}, slog.New(slog.NewTextHandler(io.Discard, nil)),
		&HTTPHandler{}, verifier, idempotency.NewMemoryStore(time.Hour),
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))

	for _, path := range []string{
		"/v1/connectors",
		"/v1/connectors/33333333-3333-3333-3333-333333333333/callback-endpoints",
		"/v1/connectors/33333333-3333-3333-3333-333333333333/activation-requests",
	} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		srv.server.Handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "IDEMPOTENCY") {
			t.Errorf("POST %s without a key: %d %s", path, rec.Code, rec.Body.String())
		}
	}
}
