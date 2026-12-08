package oauth2cc

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"zoikonex/integration-ecosystem/internal/domain/connector"
	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
)

// Every value below is synthetic. The secrets are distinctive strings so the
// leak checks can search for them.
const (
	testClientID     = "synthetic-client-id-7c1e"
	testClientSecret = "synthetic-client-secret-9f42"
	testScope        = "orders.read orders.write"
)

type fakeResolver struct {
	mu    sync.Mutex
	cred  *domcred.Credential
	err   error
	paths []string
}

func (f *fakeResolver) Resolve(_ context.Context, path string) (*domcred.Credential, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.paths = append(f.paths, path)
	if f.err != nil {
		return nil, f.err
	}
	if f.cred == nil {
		return nil, nil
	}
	c := *f.cred
	return &c, nil
}

// clock is a settable time source.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// tokenServer is an RFC 6749 token endpoint over TLS. Each successful request
// issues a new token, "tok-<n>".
type tokenServer struct {
	*httptest.Server
	hits      atomic.Int32
	expiresIn string // raw JSON value; "" omits the field
	// respond, when set, replaces the default success answer.
	respond func(w http.ResponseWriter, r *http.Request, n int32)
	// gate, when set, holds every request until it is closed.
	gate chan struct{}
	// arrived is signalled (non-blocking) when a request reaches the handler.
	arrived chan struct{}
}

func newTokenServer(t *testing.T) *tokenServer {
	t.Helper()
	ts := &tokenServer{expiresIn: "3600", arrived: make(chan struct{}, 64)}
	ts.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := ts.hits.Add(1)
		select {
		case ts.arrived <- struct{}{}:
		default:
		}
		if ts.gate != nil {
			<-ts.gate
		}
		if ts.respond != nil {
			ts.respond(w, r, n)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		body := fmt.Sprintf(`{"access_token":"tok-%d","token_type":"Bearer"`, n)
		if ts.expiresIn != "" {
			body += `,"expires_in":` + ts.expiresIn
		}
		_, _ = io.WriteString(w, body+"}")
	}))
	t.Cleanup(ts.Close)
	return ts
}

func (ts *tokenServer) credential() *domcred.Credential {
	return &domcred.Credential{
		ClientID: testClientID, ClientSecret: testClientSecret,
		TokenURL: ts.URL + "/oauth/token", Scope: testScope,
	}
}

type fixture struct {
	srv      *tokenServer
	resolver *fakeResolver
	clock    *clock
	logs     *bytes.Buffer
	p        *TokenProvider
}

func newFixture(t *testing.T, opts Options) *fixture {
	t.Helper()
	srv := newTokenServer(t)
	resolver := &fakeResolver{cred: srv.credential()}
	clk := &clock{now: time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)}
	logs := &bytes.Buffer{}
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	p := NewTokenProvider(resolver, srv.Client(), logger, opts)
	p.now = clk.Now
	return &fixture{srv: srv, resolver: resolver, clock: clk, logs: logs, p: p}
}

func (f *fixture) request(tenant, conn, env string) TokenRequest {
	return TokenRequest{
		TenantID: tenant, ConnectorID: conn, Environment: env,
		VaultPath:       "zoikonex/tenants/" + tenant + "/connectors/" + conn + "/production",
		ProviderBaseURL: f.srv.URL,
	}
}

func (f *fixture) token(t *testing.T, req TokenRequest) string {
	t.Helper()
	tok, err := f.p.Token(context.Background(), req)
	if err != nil {
		t.Fatalf("Token: %v", err)
	}
	return tok
}

const (
	tenantA = "aaaaaaaa-0000-0000-0000-000000000001"
	tenantB = "bbbbbbbb-0000-0000-0000-000000000002"
	connX   = "cccccccc-0000-0000-0000-000000000003"
	connY   = "dddddddd-0000-0000-0000-000000000004"
)

// ─── Acquisition ──────────────────────────────────────────────────────────────

func TestTokenRequestIsAnRFC6749ClientCredentialsGrant(t *testing.T) {
	f := newFixture(t, Options{})
	var (
		method, contentType, accept, auth string
		form                              url.Values
		path                              string
	)
	f.srv.respond = func(w http.ResponseWriter, r *http.Request, _ int32) {
		method, path = r.Method, r.URL.Path
		contentType, accept, auth = r.Header.Get("Content-Type"), r.Header.Get("Accept"), r.Header.Get("Authorization")
		_ = r.ParseForm()
		form = r.PostForm
		_, _ = io.WriteString(w, `{"access_token":"abc.DEF-123_~+/=","token_type":"bearer","expires_in":3600}`)
	}

	tok := f.token(t, f.request(tenantA, connX, "PRODUCTION"))

	if tok != "abc.DEF-123_~+/=" {
		t.Fatalf("token = %q", tok)
	}
	if method != http.MethodPost || path != "/oauth/token" {
		t.Errorf("request = %s %s, want POST /oauth/token", method, path)
	}
	if contentType != "application/x-www-form-urlencoded" || accept != "application/json" {
		t.Errorf("content-type %q accept %q", contentType, accept)
	}
	if form.Get("grant_type") != "client_credentials" || form.Get("scope") != testScope {
		t.Errorf("form = %v", form)
	}
	if form.Has("client_secret") || form.Has("client_id") {
		t.Error("client credentials must travel in the Basic header, not the body")
	}
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte(url.QueryEscape(testClientID)+":"+url.QueryEscape(testClientSecret)))
	if auth != want {
		t.Error("Authorization is not HTTP Basic over the form-encoded client id and secret")
	}
	if got := f.resolver.paths; len(got) != 1 || got[0] != f.request(tenantA, connX, "").VaultPath {
		t.Errorf("resolved paths = %v", got)
	}
}

func TestScopeIsOmittedWhenTheCredentialHasNone(t *testing.T) {
	f := newFixture(t, Options{})
	f.resolver.cred.Scope = ""
	var form url.Values
	f.srv.respond = func(w http.ResponseWriter, r *http.Request, _ int32) {
		_ = r.ParseForm()
		form = r.PostForm
		_, _ = io.WriteString(w, `{"access_token":"t1","token_type":"Bearer","expires_in":60}`)
	}
	f.token(t, f.request(tenantA, connX, ""))
	if form.Has("scope") {
		t.Errorf("scope sent although none is configured: %v", form)
	}
}

// ─── Expiry and refresh ──────────────────────────────────────────────────────

func TestTokenIsReusedUntilItsRefreshPointThenRenewed(t *testing.T) {
	f := newFixture(t, Options{}) // default margin: 5 minutes; expires_in 3600
	req := f.request(tenantA, connX, "")

	first := f.token(t, req)
	f.clock.Advance(54*time.Minute + 59*time.Second)
	if again := f.token(t, req); again != first {
		t.Fatalf("token renewed before its refresh point: %q then %q", first, again)
	}
	if n := f.srv.hits.Load(); n != 1 {
		t.Fatalf("token requests = %d, want 1", n)
	}

	f.clock.Advance(time.Second) // 55 minutes: expiry (60) minus margin (5)
	if renewed := f.token(t, req); renewed == first {
		t.Fatal("token not renewed at its refresh point")
	}
	if n := f.srv.hits.Load(); n != 2 {
		t.Fatalf("token requests = %d, want 2", n)
	}
}

func TestRefreshMarginIsConfigurable(t *testing.T) {
	f := newFixture(t, Options{RefreshMargin: 20 * time.Minute})
	req := f.request(tenantA, connX, "")

	first := f.token(t, req)
	f.clock.Advance(39 * time.Minute)
	if f.token(t, req) != first {
		t.Fatal("renewed before 60-20 minutes")
	}
	f.clock.Advance(time.Minute)
	if f.token(t, req) == first {
		t.Fatal("not renewed at 60-20 minutes")
	}
}

func TestUsableUntil(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name             string
		lifetime, margin time.Duration
		want             time.Duration
	}{
		{"margin applied", time.Hour, 5 * time.Minute, 55 * time.Minute},
		{"margin capped at half the lifetime", 10 * time.Minute, 30 * time.Minute, 5 * time.Minute},
		{"short token still reused, never past expiry", 60 * time.Second, 5 * time.Minute, 30 * time.Second},
		{"zero margin", time.Hour, 0, time.Hour},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := usableUntil(t0, tc.lifetime, tc.margin).Sub(t0)
			if got != tc.want {
				t.Errorf("usable for %s, want %s", got, tc.want)
			}
			if got > tc.lifetime {
				t.Errorf("held past expiry")
			}
		})
	}
}

func TestExpiresInAcceptsANumericStringAndFallsBackWhenAbsent(t *testing.T) {
	t.Run("numeric string", func(t *testing.T) {
		f := newFixture(t, Options{RefreshMargin: time.Minute})
		f.srv.expiresIn = `"600"`
		req := f.request(tenantA, connX, "")
		first := f.token(t, req)
		f.clock.Advance(8 * time.Minute)
		if f.token(t, req) != first {
			t.Fatal("600s token renewed at 8 minutes with a 1 minute margin")
		}
		f.clock.Advance(time.Minute)
		if f.token(t, req) == first {
			t.Fatal("600s token not renewed at 9 minutes")
		}
	})
	t.Run("absent", func(t *testing.T) {
		f := newFixture(t, Options{RefreshMargin: time.Minute})
		f.srv.expiresIn = ""
		req := f.request(tenantA, connX, "")
		first := f.token(t, req)
		f.clock.Advance(fallbackLifetime - time.Minute)
		if f.token(t, req) == first {
			t.Fatal("a token without expires_in must be treated as short-lived")
		}
	})
	t.Run("capped", func(t *testing.T) {
		_, lifetime, err := parseTokenResponse([]byte(`{"access_token":"t","token_type":"Bearer","expires_in":31536000}`))
		if err != nil || lifetime != maxLifetime {
			t.Fatalf("lifetime %s err %v, want %s", lifetime, err, maxLifetime)
		}
	})
}

func TestAFailedRenewalIsNotCachedAndTheNextCallRetries(t *testing.T) {
	f := newFixture(t, Options{})
	f.srv.respond = func(w http.ResponseWriter, _ *http.Request, n int32) {
		if n == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, `{"access_token":"recovered","token_type":"Bearer","expires_in":3600}`)
	}
	req := f.request(tenantA, connX, "")
	if _, err := f.p.Token(context.Background(), req); !errors.Is(err, ErrTokenUnavailable) || !Retryable(err) {
		t.Fatalf("first call: %v, want retryable ErrTokenUnavailable", err)
	}
	if tok := f.token(t, req); tok != "recovered" {
		t.Fatalf("second call = %q", tok)
	}
}

// ─── Concurrency ─────────────────────────────────────────────────────────────

func TestConcurrentCallersShareOneTokenRequest(t *testing.T) {
	f := newFixture(t, Options{})
	f.srv.gate = make(chan struct{})
	req := f.request(tenantA, connX, "")

	const callers = 25
	var wg sync.WaitGroup
	results := make([]string, callers)
	errs := make([]error, callers)
	for i := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = f.p.Token(context.Background(), req)
		}()
	}

	<-f.srv.arrived // the one login is in flight
	// Every caller is either waiting on it or about to find it in flight.
	time.Sleep(50 * time.Millisecond)
	close(f.srv.gate)
	wg.Wait()

	if n := f.srv.hits.Load(); n != 1 {
		t.Fatalf("token requests = %d, want 1", n)
	}
	for i := range callers {
		if errs[i] != nil || results[i] != "tok-1" {
			t.Fatalf("caller %d: %q, %v", i, results[i], errs[i])
		}
	}
}

func TestACallerGivingUpDoesNotFailTheOthers(t *testing.T) {
	f := newFixture(t, Options{})
	f.srv.gate = make(chan struct{})
	req := f.request(tenantA, connX, "")

	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	leaderErr := make(chan error, 1)
	go func() {
		_, err := f.p.Token(leaderCtx, req)
		leaderErr <- err
	}()
	<-f.srv.arrived

	follower := make(chan string, 1)
	go func() {
		tok, _ := f.p.Token(context.Background(), req)
		follower <- tok
	}()

	cancelLeader()
	if err := <-leaderErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("leader: %v, want context.Canceled", err)
	}
	close(f.srv.gate)
	if tok := <-follower; tok != "tok-1" {
		t.Fatalf("follower got %q; the shared login must survive the starter cancelling", tok)
	}
	if n := f.srv.hits.Load(); n != 1 {
		t.Fatalf("token requests = %d, want 1", n)
	}
}

// ─── Isolation ───────────────────────────────────────────────────────────────

func TestCacheIsIsolatedByTenantConnectorAndEnvironment(t *testing.T) {
	f := newFixture(t, Options{})

	keys := []TokenRequest{
		f.request(tenantA, connX, "PRODUCTION"),
		f.request(tenantB, connX, "PRODUCTION"), // same connector, other tenant
		f.request(tenantA, connY, "PRODUCTION"), // same tenant, other connector
		f.request(tenantA, connX, "SANDBOX"),    // same pair, other environment
	}
	seen := map[string]bool{}
	for _, k := range keys {
		tok := f.token(t, k)
		if seen[tok] {
			t.Fatalf("token %q handed to two different keys", tok)
		}
		seen[tok] = true
	}
	if n := f.srv.hits.Load(); n != int32(len(keys)) {
		t.Fatalf("token requests = %d, want %d", n, len(keys))
	}

	// Each key keeps its own token; environment matching is case-insensitive
	// and empty means PRODUCTION.
	if f.token(t, f.request(tenantA, connX, "")) != "tok-1" ||
		f.token(t, f.request(tenantA, connX, "production")) != "tok-1" ||
		f.token(t, f.request(tenantB, connX, "PRODUCTION")) != "tok-2" {
		t.Fatal("a key was answered with another key's token")
	}
	if n := f.srv.hits.Load(); n != int32(len(keys)) {
		t.Fatalf("cache misses on repeat calls: %d requests", n)
	}
}

func TestInvalidateDropsOnlyThatKey(t *testing.T) {
	f := newFixture(t, Options{})
	a := f.request(tenantA, connX, "")
	b := f.request(tenantB, connX, "")
	tokA, tokB := f.token(t, a), f.token(t, b)

	f.p.Invalidate(tenantA, connX, "", tokA)

	if f.token(t, a) == tokA {
		t.Fatal("invalidated token still served")
	}
	if f.token(t, b) != tokB {
		t.Fatal("invalidating one tenant dropped another tenant's token")
	}
	if n := f.srv.hits.Load(); n != 3 {
		t.Fatalf("token requests = %d, want 3", n)
	}
}

func TestGatewayTokensScopesByConnectorAndUsesItsBaseURL(t *testing.T) {
	f := newFixture(t, Options{})
	g := GatewayTokens{Provider: f.p}
	connA := &connector.Connector{TenantID: tenantA, ConnectorID: connX, BaseURL: f.srv.URL + "/api", VaultCredentialPath: "path-a"}
	connB := &connector.Connector{TenantID: tenantB, ConnectorID: connX, BaseURL: f.srv.URL + "/api", VaultCredentialPath: "path-b"}

	tA, err := g.Token(context.Background(), connA, "path-a")
	if err != nil {
		t.Fatal(err)
	}
	tB, err := g.Token(context.Background(), connB, "path-b")
	if err != nil {
		t.Fatal(err)
	}
	if tA == tB {
		t.Fatal("two tenants on one connector share a token")
	}
	// Cached under PRODUCTION, the gateway's environment.
	if tok, _ := f.p.Token(context.Background(), TokenRequest{TenantID: tenantA, ConnectorID: connX, Environment: "PRODUCTION"}); tok != tA {
		t.Fatal("gateway token not cached under PRODUCTION")
	}
	g.Invalidate(connA, tA)
	if again, _ := g.Token(context.Background(), connA, "path-a"); again == tA {
		t.Fatal("Invalidate did not drop the gateway token")
	}

	// A connector on another host cannot use a credential whose token URL is
	// on this one.
	foreign := &connector.Connector{TenantID: tenantA, ConnectorID: connY, BaseURL: "https://provider.example", VaultCredentialPath: "path-y"}
	before := f.srv.hits.Load()
	if _, err := g.Token(context.Background(), foreign, "path-y"); !errors.Is(err, ErrTokenURLRefused) {
		t.Fatalf("cross-host: %v, want ErrTokenURLRefused", err)
	}
	if f.srv.hits.Load() != before {
		t.Fatal("client credentials were sent to a host the connector does not name")
	}
}

// ─── Token URL validation ────────────────────────────────────────────────────

func TestCheckTokenURL(t *testing.T) {
	cases := []struct {
		name, token, base string
		ok                bool
	}{
		{"same host", "https://auth.provider.example/oauth/token", "https://auth.provider.example/v1", true},
		{"same host, other port", "https://api.provider.example:8443/token", "https://api.provider.example", true},
		{"host case and trailing dot", "https://API.Provider.Example./token", "https://api.provider.example", true},
		{"http token url", "http://api.provider.example/token", "https://api.provider.example", false},
		{"relative", "/oauth/token", "https://api.provider.example", false},
		{"empty", "", "https://api.provider.example", false},
		{"no host", "https:///token", "https://api.provider.example", false},
		{"embedded credentials", "https://user:pass@api.provider.example/token", "https://api.provider.example", false},
		{"other host", "https://attacker.example/token", "https://api.provider.example", false},
		{"sibling subdomain", "https://auth.provider.example/token", "https://api.provider.example", false},
		{"suffix trick", "https://api.provider.example.attacker.example/token", "https://api.provider.example", false},
		{"connector without base url", "https://api.provider.example/token", "", false},
		{"unparseable", "https://api.provider.example/%zz", "https://api.provider.example", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := CheckTokenURL(tc.token, tc.base)
			if tc.ok && err != nil {
				t.Fatalf("refused: %v", err)
			}
			if !tc.ok && !errors.Is(err, ErrTokenURLRefused) {
				t.Fatalf("err = %v, want ErrTokenURLRefused", err)
			}
			if err != nil && strings.Contains(err.Error(), "pass") {
				t.Fatal("error repeats URL credentials")
			}
		})
	}
}

func TestRefusedTokenURLsAreNeverContacted(t *testing.T) {
	for name, mutate := range map[string]func(f *fixture, req *TokenRequest){
		"plain http": func(f *fixture, _ *TokenRequest) {
			f.resolver.cred.TokenURL = strings.Replace(f.srv.URL, "https://", "http://", 1) + "/oauth/token"
		},
		"cross host": func(f *fixture, req *TokenRequest) {
			// The token server answers on 127.0.0.1; the connector names localhost.
			req.ProviderBaseURL = strings.Replace(f.srv.URL, "127.0.0.1", "localhost", 1)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, Options{})
			req := f.request(tenantA, connX, "")
			mutate(f, &req)
			_, err := f.p.Token(context.Background(), req)
			if !errors.Is(err, ErrTokenURLRefused) || Retryable(err) {
				t.Fatalf("err = %v, want non-retryable ErrTokenURLRefused", err)
			}
			if n := f.srv.hits.Load(); n != 0 {
				t.Fatalf("token endpoint contacted %d times", n)
			}
		})
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	var followed atomic.Int32
	elsewhere := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followed.Add(1) }))
	defer elsewhere.Close()

	f := newFixture(t, Options{})
	f.srv.respond = func(w http.ResponseWriter, r *http.Request, _ int32) {
		http.Redirect(w, r, elsewhere.URL+"/token", http.StatusTemporaryRedirect)
	}
	_, err := f.p.Token(context.Background(), f.request(tenantA, connX, ""))
	if !errors.Is(err, ErrTokenRejected) {
		t.Fatalf("err = %v, want ErrTokenRejected", err)
	}
	if followed.Load() != 0 {
		t.Fatal("redirect followed: the client secret would have gone to another host")
	}
}

// ─── Missing credentials and bad answers ─────────────────────────────────────

func TestMissingCredentialsAreRefusedBeforeAnyRequest(t *testing.T) {
	cases := map[string]func(f *fixture, req *TokenRequest){
		"resolver error":   func(f *fixture, _ *TokenRequest) { f.resolver.err = errors.New("vault: path not found") },
		"no credential":    func(f *fixture, _ *TokenRequest) { f.resolver.cred = nil },
		"no client id":     func(f *fixture, _ *TokenRequest) { f.resolver.cred.ClientID = "" },
		"no client secret": func(f *fixture, _ *TokenRequest) { f.resolver.cred.ClientSecret = " " },
		"no token url":     func(f *fixture, _ *TokenRequest) { f.resolver.cred.TokenURL = "" },
		"no tenant":        func(_ *fixture, req *TokenRequest) { req.TenantID = "" },
		"no connector":     func(_ *fixture, req *TokenRequest) { req.ConnectorID = "" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, Options{})
			req := f.request(tenantA, connX, "")
			mutate(f, &req)
			_, err := f.p.Token(context.Background(), req)
			if !errors.Is(err, ErrNoCredential) || Retryable(err) {
				t.Fatalf("err = %v, want non-retryable ErrNoCredential", err)
			}
			if n := f.srv.hits.Load(); n != 0 {
				t.Fatalf("token endpoint contacted %d times", n)
			}
		})
	}
}

func TestTokenEndpointAnswersAreClassified(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"invalid client", 401, `{"error":"invalid_client"}`, ErrTokenRejected},
		{"bad request", 400, `not json`, ErrTokenRejected},
		{"server error", 502, ``, ErrTokenUnavailable},
		{"no access token", 200, `{"token_type":"Bearer","expires_in":3600}`, ErrInvalidTokenResponse},
		{"not json", 200, `<html>ok</html>`, ErrInvalidTokenResponse},
		{"not a bearer token", 200, `{"access_token":"t","token_type":"mac","expires_in":3600}`, ErrInvalidTokenResponse},
		{"header injection", 200, "{\"access_token\":\"t\\r\\nX-Evil: 1\",\"token_type\":\"Bearer\"}", ErrInvalidTokenResponse},
		{"space in token", 200, `{"access_token":"a b","token_type":"Bearer"}`, ErrInvalidTokenResponse},
		{"zero expiry", 200, `{"access_token":"t","token_type":"Bearer","expires_in":0}`, ErrInvalidTokenResponse},
		{"negative expiry", 200, `{"access_token":"t","token_type":"Bearer","expires_in":"-5"}`, ErrInvalidTokenResponse},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, Options{})
			f.srv.respond = func(w http.ResponseWriter, _ *http.Request, _ int32) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}
			_, err := f.p.Token(context.Background(), f.request(tenantA, connX, ""))
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if Retryable(err) != errors.Is(tc.want, ErrTokenUnavailable) {
				t.Fatalf("Retryable(%v) = %v", err, Retryable(err))
			}
		})
	}
}

func TestOnlyTheOAuthErrorCodeIsSurfaced(t *testing.T) {
	f := newFixture(t, Options{})
	f.srv.respond = func(w http.ResponseWriter, _ *http.Request, _ int32) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":"invalid_client","error_description":"client `+testClientID+` unknown"}`)
	}
	_, err := f.p.Token(context.Background(), f.request(tenantA, connX, ""))
	if err == nil || !strings.Contains(err.Error(), "invalid_client") {
		t.Fatalf("err = %v, want the RFC 6749 error code", err)
	}
	if strings.Contains(err.Error(), testClientID) || strings.Contains(err.Error(), "unknown") {
		t.Fatalf("error_description leaked into the error: %v", err)
	}
}

// ─── Leakage ─────────────────────────────────────────────────────────────────

// Drives success and every failure shape through one logger, with response
// bodies that echo the credential, and checks that no secret reaches a log
// line or an error.
func TestCredentialsAndTokensNeverReachLogsOrErrors(t *testing.T) {
	const issued = "issued-access-token-5d3a"
	echo := "client " + testClientID + " secret " + testClientSecret + " token " + issued

	responders := []func(w http.ResponseWriter, r *http.Request, n int32){
		func(w http.ResponseWriter, _ *http.Request, _ int32) {
			_, _ = io.WriteString(w, `{"access_token":"`+issued+`","token_type":"Bearer","expires_in":3600}`)
		},
		func(w http.ResponseWriter, _ *http.Request, _ int32) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":"invalid_client","error_description":"`+echo+`"}`)
		},
		func(w http.ResponseWriter, _ *http.Request, _ int32) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, echo)
		},
		func(w http.ResponseWriter, _ *http.Request, _ int32) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, echo)
		},
		func(w http.ResponseWriter, _ *http.Request, _ int32) {
			_, _ = io.WriteString(w, `{"access_token":"`+issued+` x","token_type":"`+testClientSecret+`"}`)
		},
		func(w http.ResponseWriter, _ *http.Request, _ int32) {
			_, _ = io.WriteString(w, `{"access_token":"`+issued+`","token_type":"Bearer","expires_in":"`+testClientSecret+`"}`)
		},
	}

	f := newFixture(t, Options{})
	var errs []string
	for i, respond := range responders {
		f.srv.respond = respond
		_, err := f.p.Token(context.Background(), f.request(tenantA, fmt.Sprintf("conn-%d", i), ""))
		if err != nil {
			errs = append(errs, err.Error())
		}
	}
	// A token URL that is refused, and a transport failure.
	f.resolver.cred.TokenURL = "https://user:" + testClientSecret + "@" + strings.TrimPrefix(f.srv.URL, "https://")
	if _, err := f.p.Token(context.Background(), f.request(tenantA, "conn-url", "")); err != nil {
		errs = append(errs, err.Error())
	}
	f.resolver.cred.TokenURL = f.srv.URL + "/token?client_secret=" + testClientSecret
	f.srv.Close()
	if _, err := f.p.Token(context.Background(), f.request(tenantA, "conn-down", "")); err != nil {
		errs = append(errs, err.Error())
	}

	if len(errs) != len(responders)+1 {
		t.Fatalf("expected %d failures, got %d: %v", len(responders)+1, len(errs), errs)
	}
	haystack := f.logs.String() + "\n" + strings.Join(errs, "\n")
	basic := base64.StdEncoding.EncodeToString([]byte(url.QueryEscape(testClientID) + ":" + url.QueryEscape(testClientSecret)))
	for _, secret := range []string{testClientSecret, testClientID, issued, basic} {
		if strings.Contains(haystack, secret) {
			t.Errorf("a credential or token appeared in logs or errors")
		}
	}
	if !strings.Contains(f.logs.String(), "oauth2 client-credentials token issued") {
		t.Error("the successful issue was not logged at all")
	}
}

// ─── Token-specific invalidation ─────────────────────────────────────────────

// A call left with T1; T1 reached its refresh point and another call renewed it
// to T2; only then did the first call's 401 arrive. Invalidating T1 must keep T2.
func TestLate401ForAnOlderTokenKeepsTheRenewedOne(t *testing.T) {
	f := newFixture(t, Options{})
	req := f.request(tenantA, connX, "")

	t1 := f.token(t, req)
	f.clock.Advance(55 * time.Minute) // refresh point of a 3600s token, 5m margin
	t2 := f.token(t, req)
	if t1 == t2 {
		t.Fatal("setup: token was not renewed")
	}

	f.p.Invalidate(tenantA, connX, "", t1)

	if got := f.token(t, req); got != t2 {
		t.Fatalf("late 401 for %s evicted %s (now %s)", t1, t2, got)
	}
	if n := f.srv.hits.Load(); n != 2 {
		t.Fatalf("token requests = %d, want 2", n)
	}
}

func TestInvalidatingTheCachedTokenForcesANewOne(t *testing.T) {
	f := newFixture(t, Options{})
	req := f.request(tenantA, connX, "")
	cached := f.token(t, req)

	// Neither an empty value nor a token that is not cached evicts anything.
	f.p.Invalidate(tenantA, connX, "", "")
	f.p.Invalidate(tenantA, connX, "", "tok-999")
	if f.token(t, req) != cached || f.srv.hits.Load() != 1 {
		t.Fatal("an empty or unknown token evicted the cached one")
	}

	f.p.Invalidate(tenantA, connX, "production", cached) // environment is case-insensitive
	if again := f.token(t, req); again == cached {
		t.Fatal("the refused token is still served")
	}
	if n := f.srv.hits.Load(); n != 2 {
		t.Fatalf("token requests = %d, want 2", n)
	}
}

// A 401 for T1 arrives while T1's renewal is in flight: T1 is no longer cached,
// so the invalidation is a no-op and the renewal's token is cached and served.
func TestInvalidationDuringAnInFlightRenewalKeepsTheRenewal(t *testing.T) {
	f := newFixture(t, Options{})
	req := f.request(tenantA, connX, "")
	t1 := f.token(t, req)

	f.clock.Advance(55 * time.Minute)
	f.srv.gate = make(chan struct{})
	renewed := make(chan string, 1)
	go func() {
		tok, _ := f.p.Token(context.Background(), req)
		renewed <- tok
	}()
	<-f.srv.arrived // drain the initial login's signal
	<-f.srv.arrived // the renewal has reached the token endpoint

	f.p.Invalidate(tenantA, connX, "", t1)
	close(f.srv.gate)
	t2 := <-renewed

	if t2 == t1 || t2 == "" {
		t.Fatalf("renewal returned %q", t2)
	}
	if got := f.token(t, req); got != t2 {
		t.Fatalf("served %q after the renewal, want %q", got, t2)
	}
	if n := f.srv.hits.Load(); n != 2 {
		t.Fatalf("token requests = %d, want 2", n)
	}
}

// Concurrent Token and Invalidate on one key, plus traffic on another key. Run
// under -race this is the data-race check; without it, it checks that every
// caller only ever gets a token the endpoint actually issued, and that the
// other key is never disturbed.
func TestConcurrentInvalidationAndRefreshAreSafe(t *testing.T) {
	f := newFixture(t, Options{})
	hot := f.request(tenantA, connX, "")
	other := f.request(tenantB, connY, "")
	otherTok := f.token(t, other)

	const workers, rounds = 8, 40
	var wg sync.WaitGroup
	errs := make(chan error, workers*rounds)
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range rounds {
				tok, err := f.p.Token(context.Background(), hot)
				if err != nil {
					errs <- err
					return
				}
				if !strings.HasPrefix(tok, "tok-") {
					errs <- fmt.Errorf("unexpected token %q", tok)
					return
				}
				if (w+i)%3 == 0 {
					f.p.Invalidate(tenantA, connX, "", tok)
				}
				if (w+i)%10 == 0 {
					f.clock.Advance(time.Minute)
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	// 320 calls advanced the clock 32 minutes (one per ten): the other key's 55-minute
	// refresh point has not been reached, so it must still hold its token.
	if got := f.token(t, other); got != otherTok {
		t.Fatal("activity on one key disturbed another key's token")
	}
}

func TestInvalidateIsIsolatedAcrossConnectorsAndTenants(t *testing.T) {
	f := newFixture(t, Options{})
	ax, ay, bx := f.request(tenantA, connX, ""), f.request(tenantA, connY, ""), f.request(tenantB, connX, "")
	tAX, tAY, tBX := f.token(t, ax), f.token(t, ay), f.token(t, bx)

	// Another connector's or tenant's token named under this key: no effect.
	f.p.Invalidate(tenantA, connX, "", tAY)
	f.p.Invalidate(tenantA, connX, "", tBX)
	// This key's token named under another key: no effect either.
	f.p.Invalidate(tenantA, connY, "", tAX)
	f.p.Invalidate(tenantB, connX, "", tAX)
	if f.token(t, ax) != tAX || f.token(t, ay) != tAY || f.token(t, bx) != tBX || f.srv.hits.Load() != 3 {
		t.Fatal("an invalidation crossed a connector or tenant boundary")
	}

	f.p.Invalidate(tenantA, connX, "", tAX)
	if f.token(t, ax) == tAX {
		t.Fatal("own token not invalidated")
	}
	if f.token(t, ay) != tAY || f.token(t, bx) != tBX {
		t.Fatal("invalidating one key evicted another")
	}
	if n := f.srv.hits.Load(); n != 4 {
		t.Fatalf("token requests = %d, want 4", n)
	}
}

// ─── Gateway Vault-path guard ────────────────────────────────────────────────

// The gateway caches under PRODUCTION, so it must only ever be given the
// connector's production credential path. A sandbox path is refused before any
// credential is read or token requested, and nothing is cached.
func TestGatewayTokensRefusesAnyPathButTheProductionCredential(t *testing.T) {
	f := newFixture(t, Options{})
	g := GatewayTokens{Provider: f.p}
	conn := &connector.Connector{
		TenantID: tenantA, ConnectorID: connX, BaseURL: f.srv.URL,
		VaultCredentialPath: "zoikonex/tenants/" + tenantA + "/connectors/" + connX + "/production",
		SandboxVaultPath:    "zoikonex/tenants/" + tenantA + "/connectors/" + connX + "/sandbox",
	}

	for name, path := range map[string]string{
		"sandbox path": conn.SandboxVaultPath,
		"other path":   "zoikonex/tenants/" + tenantB + "/connectors/" + connX + "/production",
		"empty path":   "",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := g.Token(context.Background(), conn, path)
			if !errors.Is(err, ErrNotProductionCredential) || !errors.Is(err, ErrNoCredential) {
				t.Fatalf("err = %v, want ErrNotProductionCredential", err)
			}
		})
	}
	if f.srv.hits.Load() != 0 || len(f.resolver.paths) != 0 {
		t.Fatal("a refused path still reached Vault or the token endpoint")
	}

	// A connector with no production credential refuses even an empty path.
	bare := *conn
	bare.VaultCredentialPath = ""
	if _, err := g.Token(context.Background(), &bare, ""); !errors.Is(err, ErrNotProductionCredential) {
		t.Fatalf("connector without a credential path: %v", err)
	}

	// The production path works and is what gets resolved.
	if _, err := g.Token(context.Background(), conn, conn.VaultCredentialPath); err != nil {
		t.Fatalf("production path refused: %v", err)
	}
	if got := f.resolver.paths; len(got) != 1 || got[0] != conn.VaultCredentialPath {
		t.Fatalf("resolved %v, want only the production path", got)
	}
}
