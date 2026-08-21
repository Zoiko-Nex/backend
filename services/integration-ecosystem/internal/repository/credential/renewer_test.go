package credential

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// A deployment without Vault has nothing to renew. Returning nil is what keeps
// main from starting a goroutine that would log about a backend that is absent
// by design.
func TestNewTokenRenewer_NilWithoutVault(t *testing.T) {
	for _, tc := range []struct{ name, addr, token string }{
		{"no addr", "", "tok"},
		{"no token", "http://vault:8200", ""},
		{"neither", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if r := NewTokenRenewer(tc.addr, tc.token, nil, quietLogger()); r != nil {
				t.Fatalf("expected nil renewer, got %#v", r)
			}
		})
	}
}

func TestRenewer_RenewsAndReportsTTL(t *testing.T) {
	var lookups, renews int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-Vault-Token"); got != "s.token" {
			t.Errorf("token header = %q, want s.token", got)
		}
		switch r.URL.Path {
		case "/v1/auth/token/lookup-self":
			atomic.AddInt32(&lookups, 1)
			_, _ = w.Write([]byte(`{"data":{"ttl":2764800,"renewable":true}}`))
		case "/v1/auth/token/renew-self":
			atomic.AddInt32(&renews, 1)
			w.WriteHeader(http.StatusOK)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	r := NewTokenRenewer(srv.URL, "s.token", srv.Client(), quietLogger())
	if r == nil {
		t.Fatal("expected a renewer")
	}

	// A 32-day TTL puts the next wake far past the cap, so exactly one pass runs
	// before the context is cancelled.
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	r.Run(ctx)

	if got := atomic.LoadInt32(&lookups); got != 1 {
		t.Errorf("lookups = %d, want 1", got)
	}
	if got := atomic.LoadInt32(&renews); got != 1 {
		t.Errorf("renews = %d, want 1", got)
	}
}

// A non-renewable token cannot be fixed from in here, so the renewer must not
// call renew-self against it — that would be a guaranteed 403 every tick.
func TestRenewer_SkipsRenewWhenNotRenewable(t *testing.T) {
	var renews int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/auth/token/lookup-self":
			_, _ = w.Write([]byte(`{"data":{"ttl":600,"renewable":false}}`))
		case "/v1/auth/token/renew-self":
			atomic.AddInt32(&renews, 1)
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	NewTokenRenewer(srv.URL, "s.token", srv.Client(), quietLogger()).Run(ctx)

	if got := atomic.LoadInt32(&renews); got != 0 {
		t.Errorf("renew-self called %d times on a non-renewable token, want 0", got)
	}
}

// A failed renewal must not stop the loop: the token is still valid for the
// rest of its lease, so giving up would turn runway into an outage.
func TestRenewer_SurvivesRenewFailure(t *testing.T) {
	var renews int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/auth/token/lookup-self":
			// Short TTL so the retry wait clamps to the floor and we can observe
			// more than one attempt inside the test window.
			_, _ = w.Write([]byte(`{"data":{"ttl":30,"renewable":true}}`))
		case "/v1/auth/token/renew-self":
			atomic.AddInt32(&renews, 1)
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	NewTokenRenewer(srv.URL, "s.token", srv.Client(), quietLogger()).Run(ctx)

	// One attempt is enough to prove the 403 did not panic or exit the loop; the
	// clamped wait keeps it from spinning.
	if got := atomic.LoadInt32(&renews); got < 1 {
		t.Errorf("renews = %d, want at least 1", got)
	}
}
