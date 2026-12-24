package invocation

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"zoikonex/integration-ecosystem/internal/domain/capability"
	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
	"zoikonex/integration-ecosystem/internal/domain/invocation"
	"zoikonex/integration-ecosystem/internal/repository/egress"
)

// Interpreted writes with no body are sent on a connection used once, so Go's
// HTTP client has no reused connection to resend them on, and no write's
// redirect is followed. Reads, writes with a body and uninterpreted providers
// keep the configured client.

// invokeWith calls op through a usecase built on client, as a provider with
// (interpreted) or without an interpreter.
func invokeWith(t *testing.T, client *http.Client, baseURL string, op *capability.Operation, interpreted bool, body []byte) (*Result, *fakeLedger, error) {
	t.Helper()
	uc, ledger := usecaseWith(t, client, baseURL, op, interpreted)
	res, err := uc.Invoke(context.Background(), Request{
		ConnectorID: activeConnector(baseURL).ConnectorID, Operation: op.OperationName, Body: body, IdempotencyKey: "k-oneshot-1",
	})
	return res, ledger, err
}

func usecaseWith(t *testing.T, client *http.Client, baseURL string, op *capability.Operation, interpreted bool) (Usecase, *fakeLedger) {
	t.Helper()
	conn := activeConnector(baseURL)
	opts := Options{}
	if interpreted {
		opts.Interpreters = map[string]ResponseInterpreter{conn.ProviderName: methodInterpreter{}}
	}
	ledger := &fakeLedger{}
	var n atomic.Int64
	uc := NewUsecase(&fakeConnectorRepo{conn: conn}, &fakeOperationRepo{op: op}, ledger,
		&fakeResolver{cred: &domcred.Credential{Value: "sk_test_123"}}, &fakeDLQ{}, NewRateLimiter(), client,
		slog.New(slog.NewTextHandler(io.Discard, nil)), opts, func() string { return fmt.Sprintf("inv_%d", n.Add(1)) })
	return asCaller{Usecase: uc, tenantID: conn.TenantID}, ledger
}

func readOp() *capability.Operation {
	op := certifiedOp(true)
	op.HTTPMethod = http.MethodGet
	op.PathTemplate = "/v1/read"
	return op
}

// testEgressClient is the production egress client, allowed to reach the
// test server on 127.0.0.1 over plain HTTP.
func testEgressClient() *http.Client {
	return egress.NewGuard(egress.Policy{AllowInsecureHTTP: true, AllowPrivateAddresses: true}).NewClient(0)
}

// The provider reads the whole bodyless write and closes the connection
// without answering. The client must not send it again.
func TestABodylessWriteIsSentOnceWhenTheConnectionDrops(t *testing.T) {
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		t.Run(method, func(t *testing.T) {
			p := startDroppingProvider(t, true)
			res, ledger, err := keepAliveCall(t, p, writeOp(method), true, nil)

			got := p.requests("/v1/write")
			if len(got) != 1 {
				t.Fatalf("the provider received the bodyless write %d times, want exactly 1", len(got))
			}
			if got[0].method != method || got[0].idempotencyKey != "k-transport-1" || got[0].body != "" {
				t.Errorf("the write arrived as %+v; want %s with its Idempotency-Key and no body", got[0], method)
			}
			if !got[0].connClose {
				t.Error("the write was not sent on a connection closed after it")
			}
			if err == nil || res == nil || res.Outcome != invocation.OutcomeOutcomeUnknown {
				t.Errorf("result = %+v, %v; want OUTCOME_UNKNOWN with an error", res, err)
			}
			if len(ledger.records) != 1 || ledger.records[0].Attempts != 1 {
				t.Errorf("ledger = %+v, want one row of one attempt", ledger.records)
			}
		})
	}
}

// The same drop with the client's resend left in place, for comparison: an
// uninterpreted provider's bodyless write (Stripe, operator-registered) keeps
// the client's behaviour and is resent on a fresh connection.
func TestAnUninterpretedBodylessWriteKeepsTheTransportBehaviour(t *testing.T) {
	p := newDroppingProvider(t)
	if _, _, err := keepAliveCall(t, p, writeOp(http.MethodPost), false, nil); err != nil {
		t.Fatalf("uninterpreted bodyless write: %v", err)
	}
	if n := len(p.requests("/v1/write")); n != 2 {
		t.Errorf("the provider received the write %d times, want 2 (unchanged transport behaviour)", n)
	}
}

// connCounter is a provider that answers everything and counts connections.
type connCounter struct {
	srv     *httptest.Server
	conns   atomic.Int64
	mu      sync.Mutex
	reqs    []receivedRequest
	answers func(w http.ResponseWriter, r *http.Request) bool
}

func newConnCounter(t *testing.T, answers func(w http.ResponseWriter, r *http.Request) bool) *connCounter {
	t.Helper()
	c := &connCounter{answers: answers}
	c.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		c.mu.Lock()
		c.reqs = append(c.reqs, receivedRequest{method: r.Method, path: r.URL.Path,
			idempotencyKey: r.Header.Get("Idempotency-Key"), body: string(body), connClose: r.Close})
		c.mu.Unlock()
		if c.answers != nil && c.answers(w, r) {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{}`)
	}))
	c.srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			c.conns.Add(1)
		}
	}
	c.srv.Start()
	t.Cleanup(c.srv.Close)
	return c
}

func (c *connCounter) requests(path string) []receivedRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []receivedRequest
	for _, r := range c.reqs {
		if r.path == path {
			out = append(out, r)
		}
	}
	return out
}

// Reads keep the configured client and its keep-alive connections; a
// bodyless write opens a connection of its own and closes it.
func TestReadsKeepTheSharedTransportAndBodylessWritesDoNot(t *testing.T) {
	for name, client := range map[string]*http.Client{"egress": testEgressClient(), "plain": {Transport: &http.Transport{}}} {
		t.Run(name, func(t *testing.T) {
			p := newConnCounter(t, nil)
			shared := client.Transport.(*http.Transport)
			read, _ := usecaseWith(t, client, p.srv.URL, readOp(), true)
			for i := 0; i < 3; i++ {
				if _, err := read.Invoke(context.Background(), Request{ConnectorID: activeConnector(p.srv.URL).ConnectorID, Operation: "calculate_tax"}); err != nil {
					t.Fatalf("read %d: %v", i, err)
				}
			}
			if n := p.conns.Load(); n != 1 {
				t.Errorf("three reads opened %d connections, want 1 (kept alive)", n)
			}
			for _, r := range p.requests("/v1/read") {
				if r.connClose {
					t.Error("a read asked for its connection to be closed")
				}
			}

			write, _ := usecaseWith(t, client, p.srv.URL, writeOp(http.MethodPost), true)
			for i := 0; i < 2; i++ {
				if _, err := write.Invoke(context.Background(), Request{ConnectorID: activeConnector(p.srv.URL).ConnectorID,
					Operation: "calculate_tax", IdempotencyKey: fmt.Sprintf("k-%d", i)}); err != nil {
					t.Fatalf("write %d: %v", i, err)
				}
			}
			if n := p.conns.Load(); n != 3 {
				t.Errorf("connections after two bodyless writes = %d, want 3 (one each)", n)
			}
			for _, r := range p.requests("/v1/write") {
				if !r.connClose || r.idempotencyKey == "" {
					t.Errorf("bodyless write arrived as %+v; want Connection: close and its Idempotency-Key", r)
				}
			}
			if shared.DisableKeepAlives {
				t.Error("the shared transport was changed")
			}
		})
	}
}

// A 307 or 308 asks for the write to be sent again elsewhere. It is never
// followed: the target receives nothing, whatever the configured client's
// policy. Reads keep the configured policy: the egress client refuses every
// redirect, a plain client follows.
func TestARedirectNeverResubmitsAWrite(t *testing.T) {
	type client struct {
		name string
		new  func() *http.Client
	}
	clients := []client{
		{"egress", testEgressClient},
		{"following", func() *http.Client { return &http.Client{Transport: &http.Transport{}} }},
	}
	for _, c := range clients {
		for _, status := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
			for _, body := range [][]byte{nil, []byte(`{"order":"synthetic-1"}`)} {
				name := fmt.Sprintf("%s/%d/body=%t", c.name, status, body != nil)
				t.Run(name, func(t *testing.T) {
					target := newConnCounter(t, nil)
					origin := newConnCounter(t, func(w http.ResponseWriter, r *http.Request) bool {
						http.Redirect(w, r, target.srv.URL+"/v1/landing", status)
						return true
					})
					_, _, _ = invokeWith(t, c.new(), origin.srv.URL, writeOp(http.MethodPost), true, body)
					if n := len(origin.requests("/v1/write")); n != 1 {
						t.Errorf("origin received the write %d times, want 1", n)
					}
					if n := len(target.reqs); n != 0 {
						t.Errorf("the redirect target received %d requests, want 0", n)
					}
				})
			}
		}
	}

	t.Run("bodyless write refused with the egress guard's error", func(t *testing.T) {
		target := newConnCounter(t, nil)
		origin := newConnCounter(t, func(w http.ResponseWriter, r *http.Request) bool {
			http.Redirect(w, r, target.srv.URL+"/v1/landing", http.StatusTemporaryRedirect)
			return true
		})
		res, _, err := invokeWith(t, testEgressClient(), origin.srv.URL, writeOp(http.MethodPost), true, nil)
		if !errors.Is(err, egress.ErrRedirect) || res == nil || res.Outcome != invocation.OutcomeOutcomeUnknown {
			t.Errorf("result = %+v, %v; want the egress redirect refusal recorded as OUTCOME_UNKNOWN", res, err)
		}
	})
	t.Run("bodyless write refused by its own rule under a following client", func(t *testing.T) {
		target := newConnCounter(t, nil)
		origin := newConnCounter(t, func(w http.ResponseWriter, r *http.Request) bool {
			http.Redirect(w, r, target.srv.URL+"/v1/landing", http.StatusPermanentRedirect)
			return true
		})
		_, _, err := invokeWith(t, &http.Client{Transport: &http.Transport{}}, origin.srv.URL, writeOp(http.MethodPost), true, nil)
		if !errors.Is(err, ErrWriteRedirectRefused) {
			t.Errorf("error = %v, want ErrWriteRedirectRefused", err)
		}
	})

	for _, c := range clients {
		t.Run("read/"+c.name, func(t *testing.T) {
			target := newConnCounter(t, nil)
			origin := newConnCounter(t, func(w http.ResponseWriter, r *http.Request) bool {
				http.Redirect(w, r, target.srv.URL+"/v1/read", http.StatusTemporaryRedirect)
				return true
			})
			_, _, _ = invokeWith(t, c.new(), origin.srv.URL, readOp(), true, nil)
			want := 1
			if c.name == "egress" {
				want = 0
			}
			if n := len(target.requests("/v1/read")); n != want {
				t.Errorf("read redirect target received %d requests, want %d (the configured policy)", n, want)
			}
		})
	}
}

// The clone carries the egress guard's controls: its dialer still refuses a
// blocked address, its TLS settings, proxy and timeouts are the same, and
// the guard's redirect refusal still speaks first. The shared transport is
// not changed.
func TestTheOneShotClientKeepsTheEgressControls(t *testing.T) {
	base := egress.NewGuard(egress.Policy{}).NewClient(7 * time.Second)
	shared := base.Transport.(*http.Transport)
	beforeKeepAlives, beforeMaxIdle := shared.DisableKeepAlives, shared.MaxIdleConns

	oneShot, err := oneShotClient(base)
	if err != nil {
		t.Fatal(err)
	}
	clone := oneShot.Transport.(*http.Transport)
	if clone == shared {
		t.Fatal("the one-shot client shares the transport")
	}
	if !clone.DisableKeepAlives || shared.DisableKeepAlives {
		t.Errorf("DisableKeepAlives: clone %t, shared %t; want true, false", clone.DisableKeepAlives, shared.DisableKeepAlives)
	}
	if oneShot.Timeout != base.Timeout {
		t.Errorf("timeout = %v, want %v", oneShot.Timeout, base.Timeout)
	}
	same := func(a, b any) bool { return reflect.ValueOf(a).Pointer() == reflect.ValueOf(b).Pointer() }
	if !same(clone.DialContext, shared.DialContext) {
		t.Error("the clone does not dial through the egress guard")
	}
	if (clone.Proxy == nil) != (shared.Proxy == nil) || (clone.Proxy != nil && !same(clone.Proxy, shared.Proxy)) {
		t.Error("the clone's proxy setting differs")
	}
	if clone.TLSHandshakeTimeout != shared.TLSHandshakeTimeout || clone.IdleConnTimeout != shared.IdleConnTimeout ||
		clone.ResponseHeaderTimeout != shared.ResponseHeaderTimeout || clone.ForceAttemptHTTP2 != shared.ForceAttemptHTTP2 ||
		clone.MaxResponseHeaderBytes != shared.MaxResponseHeaderBytes {
		t.Error("the clone's timeouts or protocol settings differ")
	}
	if (clone.TLSClientConfig == nil) != (shared.TLSClientConfig == nil) {
		t.Error("the clone's TLS configuration differs")
	}
	// The guard's dialer refuses a private address through the clone.
	if _, err := clone.DialContext(context.Background(), "tcp", "127.0.0.1:443"); !errors.Is(err, egress.ErrBlockedAddress) {
		t.Errorf("dial 127.0.0.1 through the clone = %v, want ErrBlockedAddress", err)
	}
	if err := oneShot.CheckRedirect(&http.Request{}, nil); !errors.Is(err, egress.ErrRedirect) {
		t.Errorf("redirect check = %v, want the egress guard's refusal", err)
	}
	if shared.DisableKeepAlives != beforeKeepAlives || shared.MaxIdleConns != beforeMaxIdle {
		t.Error("the shared transport was changed")
	}
}

// Through a TLS server that offers HTTP/2: the clone keeps the configured
// trust (its handshake succeeds), and, like the egress transport, it speaks
// HTTP/1.1 — the egress transport does not enable HTTP/2 (its own dialer and
// no ForceAttemptHTTP2).
func TestTheOneShotClientKeepsTLSAndTheProtocol(t *testing.T) {
	var protos sync.Map
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		protos.Store(r.Method, r.Proto)
		_, _ = io.WriteString(w, `{}`)
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	client := testEgressClient()
	// The deployment's TLS trust, as an operator would configure it: here, the
	// test server's certificate.
	client.Transport.(*http.Transport).TLSClientConfig = srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()

	if _, _, err := invokeWith(t, client, srv.URL, writeOp(http.MethodPost), true, nil); err != nil {
		t.Fatalf("bodyless write over TLS: %v", err)
	}
	if _, _, err := invokeWith(t, client, srv.URL, readOp(), true, nil); err != nil {
		t.Fatalf("read over TLS: %v", err)
	}
	for _, m := range []string{http.MethodPost, http.MethodGet} {
		if p, _ := protos.Load(m); p != "HTTP/1.1" {
			t.Errorf("%s spoke %v, want HTTP/1.1", m, p)
		}
	}
}

// Concurrent bodyless writes and reads share one usecase: each write is sent
// once, on its own connection. Run with -race.
func TestConcurrentBodylessWritesAreEachSentOnce(t *testing.T) {
	p := newConnCounter(t, nil)
	client := testEgressClient()
	write, _ := usecaseWith(t, client, p.srv.URL, writeOp(http.MethodPost), true)
	read, _ := usecaseWith(t, client, p.srv.URL, readOp(), true)
	const n = 20
	var wg sync.WaitGroup
	errs := make(chan error, 2*n)
	for i := 0; i < n; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			_, err := write.Invoke(context.Background(), Request{ConnectorID: activeConnector(p.srv.URL).ConnectorID,
				Operation: "calculate_tax", IdempotencyKey: fmt.Sprintf("k-conc-%d", i)})
			errs <- err
		}(i)
		go func() {
			defer wg.Done()
			_, err := read.Invoke(context.Background(), Request{ConnectorID: activeConnector(p.srv.URL).ConnectorID, Operation: "calculate_tax"})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("concurrent call: %v", err)
		}
	}
	writes := p.requests("/v1/write")
	if len(writes) != n {
		t.Fatalf("the provider received %d writes, want %d", len(writes), n)
	}
	keys := map[string]bool{}
	for _, r := range writes {
		if !r.connClose || keys[r.idempotencyKey] {
			t.Errorf("write %+v: want each key once, on a connection closed after it", r)
		}
		keys[r.idempotencyKey] = true
	}
}

// A transport this package cannot clone (a wrapper may hide one that would
// resend) leaves no safe way to send a bodyless write: it is refused, nothing
// sent. Writes with a body and reads still use the configured client.
type wrappingTransport struct{ inner http.RoundTripper }

func (w wrappingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return w.inner.RoundTrip(r)
}

func TestABodylessWriteIsRefusedWhenTheTransportCannotBeCloned(t *testing.T) {
	p := newConnCounter(t, nil)
	client := &http.Client{Transport: wrappingTransport{inner: &http.Transport{}}}

	res, ledger, err := invokeWith(t, client, p.srv.URL, writeOp(http.MethodPost), true, nil)
	if !errors.Is(err, ErrRequestNotPrepared) || res == nil || res.Outcome != invocation.OutcomeRejected {
		t.Errorf("result = %+v, %v; want a refusal before dispatch", res, err)
	}
	if len(p.reqs) != 0 {
		t.Errorf("%d requests sent, want none", len(p.reqs))
	}
	if len(ledger.records) != 1 || ledger.records[0].Attempts != 0 {
		t.Errorf("ledger = %+v, want one row of no attempts", ledger.records)
	}

	if _, _, err := invokeWith(t, client, p.srv.URL, writeOp(http.MethodPost), true, []byte(`{"a":1}`)); err != nil {
		t.Errorf("a write with a body: %v", err)
	}
	if _, _, err := invokeWith(t, client, p.srv.URL, readOp(), true, nil); err != nil {
		t.Errorf("a read: %v", err)
	}
	if _, _, err := invokeWith(t, client, p.srv.URL, writeOp(http.MethodPost), false, nil); err != nil {
		t.Errorf("an uninterpreted bodyless write: %v", err)
	}
	if n := len(p.reqs); n != 3 {
		t.Errorf("%d requests sent, want 3", n)
	}
}
