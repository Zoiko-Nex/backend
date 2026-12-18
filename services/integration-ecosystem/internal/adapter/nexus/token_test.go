package nexus

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
)

const (
	tenantZoiko   = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	tenantDriverX = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	connectorID   = "cccccccc-cccc-cccc-cccc-cccccccccccc"
)

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// fakeResolver returns a distinct credential per vault path, mirroring the real
// resolver: the path already encodes the tenant.
type fakeResolver struct {
	loginURL string
	err      error
}

func (f *fakeResolver) Resolve(_ context.Context, vaultPath string) (*domcred.Credential, error) {
	if f.err != nil {
		return nil, f.err
	}
	// The username differs per path so a test can tell whose credential was used.
	return &domcred.Credential{
		Username: "user-for:" + vaultPath,
		Password: "password-for:" + vaultPath,
		LoginURL: f.loginURL,
	}, nil
}

// loginServer records what it was asked and answers with a token derived from
// the submitted username, so a test can prove which credential produced a token.
type loginServer struct {
	*httptest.Server
	calls atomic.Int32
	mu    sync.Mutex
	seen  []string
}

func newLoginServer(t *testing.T) *loginServer {
	t.Helper()
	ls := &loginServer{}
	ls.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ls.calls.Add(1)
		var body struct {
			Username string `json:"username"`
			Password string `json:"password"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)

		ls.mu.Lock()
		ls.seen = append(ls.seen, body.Username)
		ls.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"token": "token-for:" + body.Username,
		})
	}))
	t.Cleanup(ls.Close)
	return ls
}

func (ls *loginServer) usernames() []string {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	return append([]string(nil), ls.seen...)
}

func newProvider(t *testing.T, ls *loginServer) *TokenProvider {
	t.Helper()
	return NewTokenProvider(&fakeResolver{loginURL: ls.URL}, ls.Client(), quiet())
}

func req(tenantID string) TokenRequest {
	return TokenRequest{
		TenantID:    tenantID,
		ConnectorID: connectorID,
		Environment: "PRODUCTION",
		VaultPath:   domcred.VaultPathFor("", tenantID, connectorID, "PRODUCTION"),
	}
}

// ─── the property that matters most ──────────────────────────────────────────

// TestTokensAreNeverSharedBetweenTenants is the reason tenant is in the cache
// key.
//
// Zoiko Mobile and DriverX Mobile hold separate MVNOC accounts on one shared
// connector. A cache keyed on connector alone would hand one brand's token to
// the other's call — a provisioning action against a live subscriber,
// authenticated as the wrong partner.
func TestTokensAreNeverSharedBetweenTenants(t *testing.T) {
	ls := newLoginServer(t)
	p := newProvider(t, ls)

	zoiko, err := p.Token(context.Background(), req(tenantZoiko))
	if err != nil {
		t.Fatalf("zoiko login failed: %v", err)
	}
	driverx, err := p.Token(context.Background(), req(tenantDriverX))
	if err != nil {
		t.Fatalf("driverx login failed: %v", err)
	}

	if zoiko == driverx {
		t.Fatal("both tenants received the same token")
	}
	if !strings.Contains(zoiko, tenantZoiko) {
		t.Errorf("zoiko's token was not derived from zoiko's credential: %s", zoiko)
	}
	if !strings.Contains(driverx, tenantDriverX) {
		t.Errorf("driverx's token was not derived from driverx's credential: %s", driverx)
	}

	// Two logins, one per account — not one login reused.
	if got := ls.calls.Load(); got != 2 {
		t.Fatalf("want 2 logins for 2 accounts, got %d", got)
	}

	// And each used its own credential.
	seen := ls.usernames()
	if len(seen) != 2 || seen[0] == seen[1] {
		t.Fatalf("the same credential was submitted twice: %v", seen)
	}
}

// TestSandboxAndProductionTokensAreSeparate is INT-LCM-010: a sandbox credential
// must not authenticate production traffic, and the cache must not let one
// stand in for the other.
func TestSandboxAndProductionTokensAreSeparate(t *testing.T) {
	ls := newLoginServer(t)
	p := newProvider(t, ls)

	prod := req(tenantZoiko)
	sandbox := prod
	sandbox.Environment = "SANDBOX"
	sandbox.VaultPath = domcred.VaultPathFor("", tenantZoiko, connectorID, "SANDBOX")

	prodToken, _ := p.Token(context.Background(), prod)
	sandboxToken, _ := p.Token(context.Background(), sandbox)

	if prodToken == sandboxToken {
		t.Fatal("sandbox and production share a cached token")
	}
	if got := ls.calls.Load(); got != 2 {
		t.Fatalf("want a login per environment, got %d", got)
	}
}

// ─── caching ─────────────────────────────────────────────────────────────────

func TestTokenIsCachedAcrossCalls(t *testing.T) {
	ls := newLoginServer(t)
	p := newProvider(t, ls)

	first, _ := p.Token(context.Background(), req(tenantZoiko))
	for i := 0; i < 20; i++ {
		again, err := p.Token(context.Background(), req(tenantZoiko))
		if err != nil {
			t.Fatalf("call %d failed: %v", i, err)
		}
		if again != first {
			t.Fatalf("call %d returned a different token", i)
		}
	}
	if got := ls.calls.Load(); got != 1 {
		t.Fatalf("21 calls produced %d logins; the token is not being cached", got)
	}
}

// TestConcurrentCallersCollapseToOneLogin: a burst on a cold cache must not
// stampede a login endpoint whose rate limit is still unknown.
func TestConcurrentCallersCollapseToOneLogin(t *testing.T) {
	ls := newLoginServer(t)
	p := newProvider(t, ls)

	const callers = 50
	var wg sync.WaitGroup
	tokens := make([]string, callers)
	errs := make([]error, callers)

	start := make(chan struct{})
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			tokens[i], errs[i] = p.Token(context.Background(), req(tenantZoiko))
		}(i)
	}
	close(start)
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("caller %d failed: %v", i, err)
		}
		if tokens[i] != tokens[0] {
			t.Fatalf("caller %d got a different token", i)
		}
	}
	if got := ls.calls.Load(); got != 1 {
		t.Fatalf("%d concurrent callers produced %d logins", callers, got)
	}
}

// TestExpiredTokenTriggersReLogin uses the injected clock rather than sleeping.
func TestExpiredTokenTriggersReLogin(t *testing.T) {
	ls := newLoginServer(t)
	p := newProvider(t, ls)

	now := time.Now()
	p.now = func() time.Time { return now }

	first, _ := p.Token(context.Background(), req(tenantZoiko))
	if ls.calls.Load() != 1 {
		t.Fatal("no initial login")
	}

	// Still inside the window: cached.
	now = now.Add(TokenLifetime - refreshMargin - time.Minute)
	if _, _ = p.Token(context.Background(), req(tenantZoiko)); ls.calls.Load() != 1 {
		t.Fatal("re-logged in while the token was still usable")
	}

	// Past the refresh margin: re-login, even though the provider's own four
	// hours have not elapsed. That margin is the point.
	now = now.Add(2 * time.Minute)
	second, err := p.Token(context.Background(), req(tenantZoiko))
	if err != nil {
		t.Fatalf("re-login failed: %v", err)
	}
	if ls.calls.Load() != 2 {
		t.Fatalf("want a second login past the margin, got %d total", ls.calls.Load())
	}
	if second == "" || first == "" {
		t.Fatal("empty token")
	}
}

// TestInvalidateForcesReLogin covers a token rejected before its expiry — a
// revoked account or a provider-side rotation.
func TestInvalidateForcesReLogin(t *testing.T) {
	ls := newLoginServer(t)
	p := newProvider(t, ls)

	rejected, _ := p.Token(context.Background(), req(tenantZoiko))
	p.Invalidate(tenantZoiko, connectorID, "PRODUCTION", rejected)
	_, _ = p.Token(context.Background(), req(tenantZoiko))

	if got := ls.calls.Load(); got != 2 {
		t.Fatalf("want 2 logins after invalidation, got %d", got)
	}
}

// TestInvalidateOnlyAffectsTheNamedTenant: one brand's 401 must not evict the
// other brand's working token.
func TestInvalidateOnlyAffectsTheNamedTenant(t *testing.T) {
	ls := newLoginServer(t)
	p := newProvider(t, ls)

	zoiko, _ := p.Token(context.Background(), req(tenantZoiko))
	driverxBefore, _ := p.Token(context.Background(), req(tenantDriverX))

	p.Invalidate(tenantZoiko, connectorID, "PRODUCTION", zoiko)
	// Naming the other tenant's token under this tenant's key must not evict
	// it either.
	p.Invalidate(tenantZoiko, connectorID, "PRODUCTION", driverxBefore)

	driverxAfter, _ := p.Token(context.Background(), req(tenantDriverX))
	if driverxAfter != driverxBefore {
		t.Fatal("invalidating zoiko evicted driverx's token")
	}
	if got := ls.calls.Load(); got != 2 {
		t.Fatalf("driverx re-logged in unnecessarily: %d logins", got)
	}
}

// sequencedProvider is a provider whose login server issues a new token on every
// login ("nexus-token-1", "-2", ...), so a test can tell an old token from a
// renewed one. The clock is the returned pointer.
func sequencedProvider(t *testing.T) (*TokenProvider, *atomic.Int32, *time.Time) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := calls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]string{"token": fmt.Sprintf("nexus-token-%d", n)})
	}))
	t.Cleanup(srv.Close)
	p := NewTokenProvider(&fakeResolver{loginURL: srv.URL}, srv.Client(), quiet())
	now := time.Now()
	p.now = func() time.Time { return now }
	return p, &calls, &now
}

// TestLate401ForAnOlderTokenKeepsTheRenewedOne: a call left with token 1, the
// token was renewed by another call, and only then did the first call's 401
// arrive. Invalidating token 1 must not discard token 2.
func TestLate401ForAnOlderTokenKeepsTheRenewedOne(t *testing.T) {
	p, calls, now := sequencedProvider(t)

	old, _ := p.Token(context.Background(), req(tenantZoiko))
	*now = now.Add(TokenLifetime) // past the refresh point: the next call renews
	renewed, _ := p.Token(context.Background(), req(tenantZoiko))
	if old == renewed {
		t.Fatal("setup: token was not renewed")
	}

	p.Invalidate(tenantZoiko, connectorID, "PRODUCTION", old)

	if got, _ := p.Token(context.Background(), req(tenantZoiko)); got != renewed {
		t.Fatal("a late 401 for the old token evicted the renewed one")
	}
	if n := calls.Load(); n != 2 {
		t.Fatalf("logins = %d, want 2", n)
	}
}

// TestInvalidateIgnoresAnEmptyOrUnknownToken: only the cached token's own value
// evicts it.
func TestInvalidateIgnoresAnEmptyOrUnknownToken(t *testing.T) {
	p, calls, _ := sequencedProvider(t)
	cached, _ := p.Token(context.Background(), req(tenantZoiko))

	p.Invalidate(tenantZoiko, connectorID, "PRODUCTION", "")
	p.Invalidate(tenantZoiko, connectorID, "PRODUCTION", "not-the-cached-token")

	if got, _ := p.Token(context.Background(), req(tenantZoiko)); got != cached || calls.Load() != 1 {
		t.Fatal("an empty or unknown token evicted the cached one")
	}
}

// ─── expiry decisions ────────────────────────────────────────────────────────

func signedJWT(exp time.Time) string {
	claims, _ := json.Marshal(map[string]int64{"exp": exp.Unix()})
	enc := base64.RawURLEncoding.EncodeToString
	return "header." + enc(claims) + ".signature"
}

// TestTokenExpClaimBeatsTheDocumentedLifetime: the provider's own answer wins
// over what MVNOC documents, which is only what it currently does.
func TestTokenExpClaimBeatsTheDocumentedLifetime(t *testing.T) {
	p := NewTokenProvider(nil, nil, quiet())
	now := time.Now()
	p.now = func() time.Time { return now }

	// A token that expires in 30 minutes, not four hours.
	shortLived := signedJWT(now.Add(30 * time.Minute))
	got := p.expiryFor(shortLived)
	want := now.Add(30 * time.Minute).Add(-refreshMargin)

	if got.Sub(want).Abs() > time.Second {
		t.Fatalf("want expiry near %s, got %s — the exp claim was ignored", want, got)
	}
	if got.After(now.Add(30 * time.Minute)) {
		t.Fatal("token would be used past its own exp claim")
	}
}

func TestOpaqueTokenFallsBackToTheDocumentedLifetime(t *testing.T) {
	p := NewTokenProvider(nil, nil, quiet())
	now := time.Now()
	p.now = func() time.Time { return now }

	got := p.expiryFor("not-a-jwt-at-all")
	want := now.Add(TokenLifetime).Add(-refreshMargin)
	if got.Sub(want).Abs() > time.Second {
		t.Fatalf("want %s, got %s", want, got)
	}
}

// TestVeryShortTokenDoesNotCauseALoginPerCall: subtracting the margin from a
// token shorter than the margin would otherwise leave it already expired.
func TestVeryShortTokenDoesNotCauseALoginPerCall(t *testing.T) {
	p := NewTokenProvider(nil, nil, quiet())
	now := time.Now()
	p.now = func() time.Time { return now }

	got := p.expiryFor(signedJWT(now.Add(3 * time.Minute)))
	if !got.After(now) {
		t.Fatalf("a 3-minute token was treated as already expired (%s)", got)
	}
	if got.Sub(now) < minTokenLifetime {
		t.Fatalf("held for %s, less than the %s floor", got.Sub(now), minTokenLifetime)
	}
}

// TestAlreadyExpiredTokenIsStillHeldBriefly: an exp in the past usually means a
// clock disagreement rather than a genuinely dead token. Holding it for the floor
// beats re-logging in on every call and hammering the endpoint.
func TestAlreadyExpiredTokenIsStillHeldBriefly(t *testing.T) {
	p := NewTokenProvider(nil, nil, quiet())
	now := time.Now()
	p.now = func() time.Time { return now }

	got := p.expiryFor(signedJWT(now.Add(-time.Hour)))
	if got.Sub(now) < minTokenLifetime {
		t.Fatalf("held for %s; expected at least the %s floor", got.Sub(now), minTokenLifetime)
	}
}

// ─── response shapes ─────────────────────────────────────────────────────────

// TestExtractTokenAcceptsTheShapesInPlay. ZN-INT-IDD-001 records the login
// response shape as unverified — testing observed "200 Login Success" without
// pinning the field name. This breadth is deliberate and temporary; when MVNOC
// confirms the shape it collapses to one field and this test is where that gets
// pinned.
func TestExtractTokenAcceptsTheShapesInPlay(t *testing.T) {
	cases := map[string]string{
		`{"token":"t1"}`:                   "t1",
		`{"access_token":"t2"}`:            "t2",
		`{"accessToken":"t3"}`:             "t3",
		`{"jwt":"t4"}`:                     "t4",
		`{"data":{"token":"t5"}}`:          "t5",
		`{"result":{"access_token":"t6"}}`: "t6",
		`{"token":"  t7  "}`:               "t7",
	}
	for body, want := range cases {
		if got := extractToken([]byte(body)); got != want {
			t.Errorf("%s: want %q, got %q", body, want, got)
		}
	}
}

func TestExtractTokenRefusesWhatIsNotOne(t *testing.T) {
	for _, body := range []string{
		`{"message":"Login Success"}`, // success with no token is not a token
		`{"token":""}`,
		`{"token":"   "}`,
		`{"token":123}`,
		`not json at all`,
		`[]`,
		`{}`,
	} {
		if got := extractToken([]byte(body)); got != "" {
			t.Errorf("%s produced a token: %q", body, got)
		}
	}
}

// TestLoginSuccessWithNoTokenIsAnError: Nexus answers business outcomes with
// HTTP 200, so a 200 alone must not be taken as having produced a token.
func TestLoginSuccessWithNoTokenIsAnError(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"message":"Login Success"}`))
	}))
	defer srv.Close()

	p := NewTokenProvider(&fakeResolver{loginURL: srv.URL}, srv.Client(), quiet())
	_, err := p.Token(context.Background(), req(tenantZoiko))

	if !errors.Is(err, ErrNoTokenInResponse) {
		t.Fatalf("want ErrNoTokenInResponse, got %v", err)
	}
	if Retryable(err) {
		t.Error("a response with no token was classified retryable")
	}
}

// ─── failure classification ──────────────────────────────────────────────────

func TestLoginFailureClassification(t *testing.T) {
	cases := []struct {
		status    int
		want      error
		retryable bool
	}{
		{http.StatusUnauthorized, ErrLoginRejected, false},
		{http.StatusForbidden, ErrLoginRejected, false},
		{http.StatusBadRequest, ErrLoginRejected, false},
		{http.StatusInternalServerError, ErrLoginUnavailable, true},
		{http.StatusBadGateway, ErrLoginUnavailable, true},
		{http.StatusServiceUnavailable, ErrLoginUnavailable, true},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprint(tc.status), func(t *testing.T) {
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
			}))
			defer srv.Close()

			p := NewTokenProvider(&fakeResolver{loginURL: srv.URL}, srv.Client(), quiet())
			_, err := p.Token(context.Background(), req(tenantZoiko))

			if !errors.Is(err, tc.want) {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
			if Retryable(err) != tc.retryable {
				t.Errorf("retryable: want %v", tc.retryable)
			}
		})
	}
}

// TestRejectedCredentialIsNotRetried is INT-API-017. Retrying a wrong password
// repeats the same answer, and on some providers locks the account.
func TestRejectedCredentialIsNotRetried(t *testing.T) {
	if Retryable(fmt.Errorf("wrapped: %w", ErrLoginRejected)) {
		t.Fatal("a rejected credential was classified retryable")
	}
	if !Retryable(fmt.Errorf("wrapped: %w", ErrLoginUnavailable)) {
		t.Fatal("a 5xx was classified non-retryable")
	}
}

// TestLoginErrorDoesNotLeakTheSubmittedCredential (INT-DPR-006). A login
// response can echo the username, so the body is not carried into the error.
func TestLoginErrorDoesNotLeakTheSubmittedCredential(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"bad password for zoiko_api_user"}`))
	}))
	defer srv.Close()

	p := NewTokenProvider(&fakeResolver{loginURL: srv.URL}, srv.Client(), quiet())
	_, err := p.Token(context.Background(), req(tenantZoiko))

	if strings.Contains(err.Error(), "zoiko_api_user") || strings.Contains(err.Error(), "password") {
		t.Fatalf("the error carries credential material: %v", err)
	}
}

func TestIncompleteCredentialFailsClosed(t *testing.T) {
	ls := newLoginServer(t)

	for name, cred := range map[string]*domcred.Credential{
		"nil":         nil,
		"no username": {Password: "p", LoginURL: ls.URL},
		"no password": {Username: "u", LoginURL: ls.URL},
		"no url":      {Username: "u", Password: "p"},
	} {
		t.Run(name, func(t *testing.T) {
			p := NewTokenProvider(stubResolver{cred: cred}, ls.Client(), quiet())
			if _, err := p.Token(context.Background(), req(tenantZoiko)); !errors.Is(err, ErrNoCredential) {
				t.Fatalf("want ErrNoCredential, got %v", err)
			}
			if ls.calls.Load() != 0 {
				t.Error("an incomplete credential was still sent to the login endpoint")
			}
		})
	}
}

func TestResolverFailureFailsClosed(t *testing.T) {
	p := NewTokenProvider(&fakeResolver{err: errors.New("vault sealed")}, http.DefaultClient, quiet())
	if _, err := p.Token(context.Background(), req(tenantZoiko)); !errors.Is(err, ErrNoCredential) {
		t.Fatalf("want ErrNoCredential, got %v", err)
	}
}

// TestTokenRequiresATenantToScopeIt: an unscoped request must be refused rather
// than fall into a shared bucket.
func TestTokenRequiresATenantToScopeIt(t *testing.T) {
	ls := newLoginServer(t)
	p := newProvider(t, ls)

	for name, r := range map[string]TokenRequest{
		"no tenant":    {ConnectorID: connectorID, VaultPath: "p"},
		"no connector": {TenantID: tenantZoiko, VaultPath: "p"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := p.Token(context.Background(), r); !errors.Is(err, ErrNoCredential) {
				t.Fatalf("want ErrNoCredential, got %v", err)
			}
		})
	}
}

// TestFailedLoginLeavesNoStaleToken: a login failure must not leave a previous
// expired token behind for the next caller.
func TestFailedLoginLeavesNoStaleToken(t *testing.T) {
	var fail atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if fail.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"token":"first-token"}`))
	}))
	defer srv.Close()

	p := NewTokenProvider(&fakeResolver{loginURL: srv.URL}, srv.Client(), quiet())
	now := time.Now()
	p.now = func() time.Time { return now }

	if _, err := p.Token(context.Background(), req(tenantZoiko)); err != nil {
		t.Fatalf("initial login failed: %v", err)
	}

	now = now.Add(TokenLifetime)
	fail.Store(true)

	token, err := p.Token(context.Background(), req(tenantZoiko))
	if err == nil {
		t.Fatal("expected the failed re-login to surface as an error")
	}
	if token != "" {
		t.Fatalf("a stale token was returned after a failed re-login: %q", token)
	}
}

type stubResolver struct{ cred *domcred.Credential }

func (s stubResolver) Resolve(context.Context, string) (*domcred.Credential, error) {
	return s.cred, nil
}

// The password is posted to login_url on every refresh, so a plain-HTTP URL is
// refused before anything is sent — even for a credential stored before
// submission enforced https.
func TestLoginRefusesPlainHTTP(t *testing.T) {
	sent := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { sent = true }))
	defer srv.Close()

	p := NewTokenProvider(&fakeResolver{loginURL: srv.URL}, srv.Client(), quiet())
	_, err := p.Token(context.Background(), TokenRequest{TenantID: "t", ConnectorID: "c", VaultPath: "v"})
	if !errors.Is(err, ErrNoCredential) {
		t.Fatalf("got %v, want ErrNoCredential", err)
	}
	if sent {
		t.Fatal("the password was sent over plain HTTP")
	}
}

// The Nexus envelope ({statusCode, message, data}) and other field names a
// login answer may use. Pinned once a real response has been seen.
func TestExtractTokenReadsTheNexusEnvelope(t *testing.T) {
	jwt := "eyJhbGciOiJIUzI1NiJ9.eyJleHAiOjE5MDAwMDAwMDB9.c2ln"
	cases := map[string]string{
		`{"statusCode":200,"message":"Login Success","data":"` + jwt + `"}`:                     jwt,
		`{"statusCode":200,"message":"Login Success","data":{"jwtToken":"t1","user":{"id":1}}}`: "t1",
		`{"statusCode":200,"data":{"authToken":"t2","refreshToken":"r"}}`:                       "t2",
		`{"Token":"t3"}`: "t3",
		`{"statusCode":200,"Data":{"Token":"t4"}}`: "t4",
	}
	for body, want := range cases {
		if got := extractToken([]byte(body)); got != want {
			t.Errorf("%s: want %q, got %q", body, want, got)
		}
	}
	for _, body := range []string{
		`{"statusCode":200,"data":"Login Success"}`,
		`{"data":{"refreshToken":"r"}}`,
	} {
		if got := extractToken([]byte(body)); got != "" {
			t.Errorf("%s produced a token: %q", body, got)
		}
	}
}

// A login refused inside a 200 envelope is a rejected credential, not a
// missing token, and the envelope's message (which can echo the username)
// stays out of the error.
func TestEnvelopeRefusalIsARejectedLogin(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"statusCode":401,"message":"Invalid password for zoiko_api_user","data":null}`))
	}))
	defer srv.Close()

	p := NewTokenProvider(&fakeResolver{loginURL: srv.URL}, srv.Client(), quiet())
	_, err := p.Token(context.Background(), req(tenantZoiko))
	if !errors.Is(err, ErrLoginRejected) {
		t.Fatalf("want ErrLoginRejected, got %v", err)
	}
	if strings.Contains(err.Error(), "zoiko_api_user") {
		t.Fatalf("the error carries the envelope message: %v", err)
	}
}

// An unrecognised success names the field layout, never a value.
func TestNoTokenErrorDescribesShapeWithoutValues(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"statusCode":200,"message":"Login Success","data":{"sessionKey":"secret-value","user":{"name":"zoiko_api_user"}}}`))
	}))
	defer srv.Close()

	p := NewTokenProvider(&fakeResolver{loginURL: srv.URL}, srv.Client(), quiet())
	_, err := p.Token(context.Background(), req(tenantZoiko))
	if !errors.Is(err, ErrNoTokenInResponse) {
		t.Fatalf("want ErrNoTokenInResponse, got %v", err)
	}
	msg := err.Error()
	if !strings.Contains(msg, "data:{sessionKey:string,user:object}") {
		t.Errorf("shape missing from %q", msg)
	}
	if strings.Contains(msg, "secret-value") || strings.Contains(msg, "zoiko_api_user") || strings.Contains(msg, "Login Success") {
		t.Fatalf("the error carries response values: %v", msg)
	}
}

// A login endpoint that accepts the connection and never answers gives up at
// the login's own deadline. Without one it would hold the call, and its
// idempotency claim, indefinitely: on the write path the caller's context is
// no longer cancellable.
func TestLoginGivesUpAtItsOwnDeadline(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() { close(release); srv.Close() })
	p := NewTokenProvider(&fakeResolver{loginURL: srv.URL}, srv.Client(), quiet())
	if p.loginTimeout != loginTimeout {
		t.Fatalf("default login timeout %v, want %v", p.loginTimeout, loginTimeout)
	}
	p.loginTimeout = 100 * time.Millisecond

	start := time.Now()
	_, err := p.Token(context.WithoutCancel(context.Background()), req(tenantZoiko))
	if !errors.Is(err, ErrLoginUnavailable) {
		t.Fatalf("got %v, want ErrLoginUnavailable", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("the login took %v to give up", elapsed)
	}
}
