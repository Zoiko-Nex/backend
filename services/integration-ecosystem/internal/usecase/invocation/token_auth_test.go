package invocation

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"zoikonex/integration-ecosystem/internal/domain/connector"
	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
	"zoikonex/integration-ecosystem/internal/domain/invocation"
	"zoikonex/integration-ecosystem/internal/repository/oauth2cc"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
)

// fakeTokenSource records how the gateway uses a token source.
type fakeTokenSource struct {
	mu          sync.Mutex
	prefix      string
	err         error
	issued      int
	invalidated int
	rejected    []string
	paths       []string
}

func (f *fakeTokenSource) Token(_ context.Context, _ *connector.Connector, vaultPath string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.paths = append(f.paths, vaultPath)
	if f.err != nil {
		return "", f.err
	}
	f.issued++
	return f.prefix + "-" + string(rune('0'+f.issued)), nil
}

func (f *fakeTokenSource) Invalidate(_ *connector.Connector, rejected string) {
	f.mu.Lock()
	f.invalidated++
	f.rejected = append(f.rejected, rejected)
	f.mu.Unlock()
}

func connectorWithAuth(baseURL, authType string) *connector.Connector {
	c := activeConnector(baseURL)
	c.AuthType = authType
	return c
}

// businessServer answers 401 to the first `unauthorized` calls, then 200, and
// records the Authorization header of each call.
type businessServer struct {
	*httptest.Server
	hits         atomic.Int32
	unauthorized int32
	mu           sync.Mutex
	auths        []string
}

func newBusinessServer(t *testing.T, unauthorized int32, tls bool) *businessServer {
	t.Helper()
	b := &businessServer{unauthorized: unauthorized}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := b.hits.Add(1)
		b.mu.Lock()
		b.auths = append(b.auths, r.Header.Get("Authorization"))
		b.mu.Unlock()
		if n <= b.unauthorized {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"ok":true}`)
	})
	if tls {
		b.Server = httptest.NewTLSServer(h)
	} else {
		b.Server = httptest.NewServer(h)
	}
	t.Cleanup(b.Close)
	return b
}

func invokeOnce(t *testing.T, h *harness) (*Result, error) {
	t.Helper()
	return h.uc.Invoke(context.Background(), Request{
		ConnectorID: "11111111-1111-1111-1111-111111111111",
		Operation:   "calculate_tax",
		Body:        []byte(`{"amount":"1.00"}`),
	})
}

func TestInvoke_OAuth2UsesTheOAuth2TokenSource(t *testing.T) {
	srv := newBusinessServer(t, 0, false)
	jwt := &fakeTokenSource{prefix: "jwt"}
	oauth := &fakeTokenSource{prefix: "oauth"}
	h := newHarness(t, connectorWithAuth(srv.URL, "OAUTH2_CLIENT_CREDENTIALS"), certifiedOp(false),
		Options{Tokens: jwt, OAuth2Tokens: oauth})

	res, err := invokeOnce(t, h)
	if err != nil || res.Status != http.StatusOK {
		t.Fatalf("Invoke: %v (status %v)", err, res)
	}
	if got := srv.auths[0]; got != "Bearer oauth-1" {
		t.Fatalf("Authorization = %q, want the OAuth2 bearer token", got)
	}
	if jwt.issued != 0 || len(jwt.paths) != 0 {
		t.Fatal("an OAuth2 connector asked the JWT_PASSWORD_GRANT source for a token")
	}
	if len(oauth.paths) != 1 || oauth.paths[0] != "zoikonex/tax/suretax" {
		t.Fatalf("token requested for paths %v, want the connector's vault path", oauth.paths)
	}
}

func TestInvoke_JWTPasswordGrantStillUsesItsOwnTokenSource(t *testing.T) {
	srv := newBusinessServer(t, 0, false)
	jwt := &fakeTokenSource{prefix: "jwt"}
	oauth := &fakeTokenSource{prefix: "oauth"}
	h := newHarness(t, connectorWithAuth(srv.URL, "JWT_PASSWORD_GRANT"), certifiedOp(false),
		Options{Tokens: jwt, OAuth2Tokens: oauth})

	if _, err := invokeOnce(t, h); err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	if got := srv.auths[0]; got != "Bearer jwt-1" {
		t.Fatalf("Authorization = %q, want the JWT bearer token", got)
	}
	if oauth.issued != 0 {
		t.Fatal("a JWT_PASSWORD_GRANT connector asked the OAuth2 source for a token")
	}
}

// API_KEY and HMAC behave exactly as before: the stored credential is attached
// as it always was, and no token source is consulted.
func TestInvoke_StaticAuthTypesAreUnchanged(t *testing.T) {
	var (
		mu                    sync.Mutex
		auth, sig, ts, gotKey string
		body                  []byte
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		auth, sig, ts = r.Header.Get("Authorization"), r.Header.Get("X-ZoikoNex-Signature"), r.Header.Get("X-ZoikoNex-Timestamp")
		gotKey = r.Header.Get("Idempotency-Key")
		body, _ = io.ReadAll(r.Body)
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer srv.Close()

	for _, authType := range []string{"API_KEY", "HMAC"} {
		t.Run(authType, func(t *testing.T) {
			jwt := &fakeTokenSource{prefix: "jwt"}
			oauth := &fakeTokenSource{prefix: "oauth"}
			h := newHarness(t, connectorWithAuth(srv.URL, authType), certifiedOp(false),
				Options{Tokens: jwt, OAuth2Tokens: oauth})
			if _, err := h.uc.Invoke(context.Background(), Request{
				ConnectorID: "11111111-1111-1111-1111-111111111111", Operation: "calculate_tax",
				Body: []byte(`{"amount":"1.00"}`), IdempotencyKey: "idem-static",
			}); err != nil {
				t.Fatalf("Invoke: %v", err)
			}
			if len(jwt.paths)+len(oauth.paths)+jwt.invalidated+oauth.invalidated != 0 {
				t.Fatal("a static-credential connector used a token source")
			}
			mu.Lock()
			defer mu.Unlock()
			if gotKey != "idem-static" {
				t.Errorf("Idempotency-Key = %q", gotKey)
			}
			switch authType {
			case "API_KEY":
				// The harness credential is Value "sk_test_123" with no header or scheme.
				if auth != "Bearer sk_test_123" || sig != "" {
					t.Fatalf("Authorization %q, signature %q", auth, sig)
				}
			case "HMAC":
				if auth != "" {
					t.Fatalf("HMAC call carried Authorization %q", auth)
				}
				mac := hmac.New(sha256.New, []byte("sk_test_123"))
				mac.Write([]byte(ts + "."))
				mac.Write(body)
				if want := "t=" + ts + ",v1=" + hex.EncodeToString(mac.Sum(nil)); ts == "" || sig != want {
					t.Fatalf("signature %q does not verify over the sent body", sig)
				}
			}
		})
	}
}

func TestInvoke_OAuth2WithoutATokenSourceIsUnsupported(t *testing.T) {
	srv := newBusinessServer(t, 0, false)
	h := newHarness(t, connectorWithAuth(srv.URL, "OAUTH2_CLIENT_CREDENTIALS"), certifiedOp(false),
		Options{Tokens: &fakeTokenSource{prefix: "jwt"}})

	_, err := invokeOnce(t, h)
	if !errors.Is(err, ErrUnsupportedAuth) {
		t.Fatalf("err = %v, want ErrUnsupportedAuth", err)
	}
	if srv.hits.Load() != 0 {
		t.Fatal("called the provider without authentication")
	}
}

func TestInvoke_OAuth2_401InvalidatesAndReauthenticatesOnce(t *testing.T) {
	t.Run("recovers", func(t *testing.T) {
		srv := newBusinessServer(t, 1, false)
		oauth := &fakeTokenSource{prefix: "oauth"}
		h := newHarness(t, connectorWithAuth(srv.URL, "OAUTH2_CLIENT_CREDENTIALS"), certifiedOp(false),
			Options{OAuth2Tokens: oauth})

		res, err := invokeOnce(t, h)
		if err != nil || res.Status != http.StatusOK {
			t.Fatalf("Invoke: %v (%v)", err, res)
		}
		if oauth.invalidated != 1 || oauth.issued != 2 {
			t.Fatalf("invalidated %d, issued %d; want 1 and 2", oauth.invalidated, oauth.issued)
		}
		// The token the provider refused is what gets invalidated, so a newer
		// one obtained meanwhile by another call survives.
		if len(oauth.rejected) != 1 || oauth.rejected[0] != "oauth-1" {
			t.Fatalf("invalidated %v, want the refused token oauth-1", oauth.rejected)
		}
		if srv.auths[0] != "Bearer oauth-1" || srv.auths[1] != "Bearer oauth-2" {
			t.Fatalf("authorizations = %v", srv.auths)
		}
	})
	t.Run("gives up after one re-login", func(t *testing.T) {
		srv := newBusinessServer(t, 100, false)
		oauth := &fakeTokenSource{prefix: "oauth"}
		h := newHarness(t, connectorWithAuth(srv.URL, "OAUTH2_CLIENT_CREDENTIALS"), certifiedOp(true),
			Options{OAuth2Tokens: oauth, MaxAttempts: 3})

		res, _ := invokeOnce(t, h)
		if res == nil || res.Status != http.StatusUnauthorized {
			t.Fatalf("result = %v, want the provider's 401 to stand", res)
		}
		if n := srv.hits.Load(); n != 2 {
			t.Fatalf("provider calls = %d, want 2 (original + one re-send)", n)
		}
		if oauth.invalidated != 1 || oauth.issued != 2 {
			t.Fatalf("invalidated %d, issued %d; want 1 and 2", oauth.invalidated, oauth.issued)
		}
	})
}

func TestInvoke_OAuth2CredentialPathMustBeTheDerivedOne(t *testing.T) {
	srv := newBusinessServer(t, 0, false)
	oauth := &fakeTokenSource{prefix: "oauth"}
	conn := connectorWithAuth(srv.URL, "OAUTH2_CLIENT_CREDENTIALS")
	conn.VaultCredentialPath = "zoikonex/tenants/99999999-9999-9999-9999-999999999999/connectors/" + conn.ConnectorID + "/production"
	h := newHarness(t, conn, certifiedOp(false), Options{OAuth2Tokens: oauth, VaultMount: "zoikonex"})

	if _, err := invokeOnce(t, h); err == nil {
		t.Fatal("a connector pointed at another tenant's credential path was invoked")
	}
	if len(oauth.paths) != 0 || srv.hits.Load() != 0 {
		t.Fatal("token requested or provider called despite a foreign credential path")
	}

	// The derived path is accepted.
	conn.VaultCredentialPath = domcred.VaultPathFor("zoikonex", conn.TenantID, conn.ConnectorID, "PRODUCTION")
	h = newHarness(t, conn, certifiedOp(false), Options{OAuth2Tokens: oauth, VaultMount: "zoikonex"})
	if _, err := invokeOnce(t, h); err != nil {
		t.Fatalf("derived path refused: %v", err)
	}
}

func TestInvoke_OAuth2LoginFailureIsRejectedWithoutCallingTheProvider(t *testing.T) {
	srv := newBusinessServer(t, 0, false)
	oauth := &fakeTokenSource{err: oauth2cc.ErrTokenRejected}
	h := newHarness(t, connectorWithAuth(srv.URL, "OAUTH2_CLIENT_CREDENTIALS"), certifiedOp(false),
		Options{OAuth2Tokens: oauth})

	res, err := invokeOnce(t, h)
	if err == nil || !strings.Contains(err.Error(), "login to suretax failed") {
		t.Fatalf("err = %v, want a login failure", err)
	}
	if res != nil && res.Status != 0 {
		t.Fatalf("result status = %d", res.Status)
	}
	if srv.hits.Load() != 0 {
		t.Fatal("provider called without a token")
	}
}

// End to end through the real OAuth2 token source: token endpoint and business
// endpoint on one TLS host, a 401 that forces exactly one new token, and no
// secret in the gateway's logs, ledger or result.
func TestInvoke_OAuth2EndToEndWithTheRealTokenSource(t *testing.T) {
	const (
		clientID     = "synthetic-e2e-client-41aa"
		clientSecret = "synthetic-e2e-secret-77b0"
	)
	var tokenRequests, businessCalls atomic.Int32
	var mu sync.Mutex
	var auths []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/token":
			n := tokenRequests.Add(1)
			_, _ = io.WriteString(w, `{"access_token":"e2e-token-`+string(rune('0'+n))+`","token_type":"Bearer","expires_in":3600}`)
		default:
			n := businessCalls.Add(1)
			mu.Lock()
			auths = append(auths, r.Header.Get("Authorization"))
			mu.Unlock()
			if n == 2 { // the second business call finds its token revoked
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = io.WriteString(w, `{"ok":true}`)
		}
	}))
	defer srv.Close()

	logs := &bytes.Buffer{}
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	resolver := &fakeResolver{cred: &domcred.Credential{
		ClientID: clientID, ClientSecret: clientSecret, TokenURL: srv.URL + "/oauth/token",
	}}
	tokens := oauth2cc.NewTokenProvider(resolver, srv.Client(), logger, oauth2cc.Options{})
	conn := connectorWithAuth(srv.URL, "OAUTH2_CLIENT_CREDENTIALS")
	conn.VaultCredentialPath = domcred.VaultPathFor("zoikonex", conn.TenantID, conn.ConnectorID, "PRODUCTION")
	ledger := &fakeLedger{}

	uc := NewUsecase(&fakeConnectorRepo{conn: conn}, &fakeOperationRepo{op: certifiedOp(false)}, ledger,
		resolver, &fakeDLQ{}, NewRateLimiter(), srv.Client(), logger,
		Options{OAuth2Tokens: oauth2cc.GatewayTokens{Provider: tokens}, VaultMount: "zoikonex"},
		func() string { return "inv_e2e" })

	ctx := context.WithValue(context.Background(), postgres.TenantIDKey, conn.TenantID)
	for i := 0; i < 3; i++ {
		res, err := uc.Invoke(ctx, Request{
			ConnectorID: conn.ConnectorID, Operation: "calculate_tax", Body: []byte(`{}`),
		})
		if err != nil || res.Status != http.StatusOK {
			t.Fatalf("call %d: %v (%v)", i+1, err, res)
		}
	}

	// Call 1 logs in; call 2 reuses the token, gets 401, logs in once more and
	// re-sends; call 3 reuses the new token.
	if n := tokenRequests.Load(); n != 2 {
		t.Fatalf("token requests = %d, want 2", n)
	}
	want := []string{"Bearer e2e-token-1", "Bearer e2e-token-1", "Bearer e2e-token-2", "Bearer e2e-token-2"}
	if strings.Join(auths, ",") != strings.Join(want, ",") {
		t.Fatalf("authorizations = %v, want %v", auths, want)
	}
	var ledgerText strings.Builder
	for _, r := range ledger.records {
		ledgerText.WriteString(r.RequestURL + r.ErrorSummary + r.ProviderResultCode + "\n")
	}
	haystack := logs.String() + ledgerText.String()
	for _, secret := range []string{clientID, clientSecret, "e2e-token-1", "e2e-token-2"} {
		if strings.Contains(haystack, secret) {
			t.Error("a credential or token reached the gateway's logs or ledger")
		}
	}
}

// ─── JWT_PASSWORD_GRANT regressions ──────────────────────────────────────────
//
// The token-source selection is shared with OAuth2, so the JWT paths that the
// change moved are pinned here: 401 handling and the derived Vault path.

func TestInvoke_JWT_401InvalidatesTheRefusedTokenAndReauthenticatesOnce(t *testing.T) {
	t.Run("recovers", func(t *testing.T) {
		srv := newBusinessServer(t, 1, false)
		jwt := &fakeTokenSource{prefix: "jwt"}
		oauth := &fakeTokenSource{prefix: "oauth"}
		h := newHarness(t, connectorWithAuth(srv.URL, "JWT_PASSWORD_GRANT"), certifiedOp(false),
			Options{Tokens: jwt, OAuth2Tokens: oauth})

		res, err := invokeOnce(t, h)
		if err != nil || res.Status != http.StatusOK {
			t.Fatalf("Invoke: %v (%v)", err, res)
		}
		if jwt.invalidated != 1 || jwt.issued != 2 || len(jwt.rejected) != 1 || jwt.rejected[0] != "jwt-1" {
			t.Fatalf("invalidated %d %v, issued %d; want the refused jwt-1 once and 2 tokens",
				jwt.invalidated, jwt.rejected, jwt.issued)
		}
		if srv.auths[0] != "Bearer jwt-1" || srv.auths[1] != "Bearer jwt-2" {
			t.Fatalf("authorizations = %v", srv.auths)
		}
		if oauth.issued+oauth.invalidated != 0 {
			t.Fatal("the OAuth2 source was used for a JWT connector")
		}
	})
	t.Run("gives up after one re-login", func(t *testing.T) {
		srv := newBusinessServer(t, 100, false)
		jwt := &fakeTokenSource{prefix: "jwt"}
		h := newHarness(t, connectorWithAuth(srv.URL, "JWT_PASSWORD_GRANT"), certifiedOp(true),
			Options{Tokens: jwt, MaxAttempts: 3})

		res, _ := invokeOnce(t, h)
		if res == nil || res.Status != http.StatusUnauthorized {
			t.Fatalf("result = %v, want the provider's 401 to stand", res)
		}
		if n := srv.hits.Load(); n != 2 || jwt.invalidated != 1 || jwt.issued != 2 {
			t.Fatalf("calls %d, invalidated %d, issued %d; want 2, 1, 2", n, jwt.invalidated, jwt.issued)
		}
	})
}

func TestInvoke_JWTCredentialPathMustBeTheDerivedOne(t *testing.T) {
	srv := newBusinessServer(t, 0, false)
	jwt := &fakeTokenSource{prefix: "jwt"}
	conn := connectorWithAuth(srv.URL, "JWT_PASSWORD_GRANT")
	conn.VaultCredentialPath = "zoikonex/tenants/99999999-9999-9999-9999-999999999999/connectors/" + conn.ConnectorID + "/production"
	h := newHarness(t, conn, certifiedOp(false), Options{Tokens: jwt, VaultMount: "zoikonex"})

	if _, err := invokeOnce(t, h); err == nil || !strings.Contains(err.Error(), "credential path is not the one derived") {
		t.Fatalf("err = %v, want the derived-path refusal", err)
	}
	if len(jwt.paths) != 0 || srv.hits.Load() != 0 {
		t.Fatal("logged in or called the provider with a foreign credential path")
	}

	conn.VaultCredentialPath = domcred.VaultPathFor("zoikonex", conn.TenantID, conn.ConnectorID, "PRODUCTION")
	h = newHarness(t, conn, certifiedOp(false), Options{Tokens: jwt, VaultMount: "zoikonex"})
	if _, err := invokeOnce(t, h); err != nil {
		t.Fatalf("derived path refused: %v", err)
	}
	if len(jwt.paths) != 1 || jwt.paths[0] != conn.VaultCredentialPath {
		t.Fatalf("token requested for %v", jwt.paths)
	}
}

// ─── OAuth2 bearer tokens never travel in clear ──────────────────────────────

func TestRequireSecureBaseURL(t *testing.T) {
	cases := []struct {
		url string
		ok  bool
	}{
		{"https://api.provider.example", true},
		{"HTTPS://api.provider.example:8443/v1", true},
		{"http://127.0.0.1:8080", true},
		{"http://127.9.9.9", true},
		{"http://[::1]:9000", true},
		{"http://[::ffff:127.0.0.1]:9000", true},
		{"http://api.provider.example", false},
		{"http://localhost:8080", false}, // a name, not a literal loopback address
		{"http://10.0.0.5", false},
		{"http://0.0.0.0", false},
		{"ftp://api.provider.example", false},
		{"https://", false},
		{"", false},
	}
	for _, tc := range cases {
		err := requireSecureBaseURL(tc.url)
		if tc.ok != (err == nil) {
			t.Errorf("%q: err = %v, want ok=%v", tc.url, err, tc.ok)
		}
		if err != nil && !errors.Is(err, ErrInsecureBaseURL) {
			t.Errorf("%q: err = %v, want ErrInsecureBaseURL", tc.url, err)
		}
	}
}

func TestInvoke_OAuth2RefusesAPlainHTTPProviderBeforeRequestingAToken(t *testing.T) {
	oauth := &fakeTokenSource{prefix: "oauth"}
	conn := connectorWithAuth("http://api.provider.example", "OAUTH2_CLIENT_CREDENTIALS")
	h := newHarness(t, conn, certifiedOp(false), Options{OAuth2Tokens: oauth})

	_, err := invokeOnce(t, h)
	if !errors.Is(err, ErrInsecureBaseURL) {
		t.Fatalf("err = %v, want ErrInsecureBaseURL", err)
	}
	if len(oauth.paths) != 0 {
		t.Fatal("a token was requested for a connector that would send it in clear")
	}
	if len(h.ledger.records) != 1 || h.ledger.records[0].Outcome != invocation.OutcomeRejected {
		t.Fatalf("ledger = %+v, want one REJECTED row", h.ledger.records)
	}
}

// The rule is OAuth2-only: other auth types keep today's behaviour on an http
// base_url (see Known limitations in API.INTEGRATION.md).
func TestInvoke_HTTPSRuleDoesNotChangeOtherAuthTypes(t *testing.T) {
	jwt := &fakeTokenSource{prefix: "jwt"}
	h := newHarness(t, connectorWithAuth("http://api.provider.example", "JWT_PASSWORD_GRANT"), certifiedOp(false),
		Options{Tokens: jwt})
	_, err := invokeOnce(t, h)
	if errors.Is(err, ErrInsecureBaseURL) {
		t.Fatal("the OAuth2 https rule was applied to JWT_PASSWORD_GRANT")
	}
	if len(jwt.paths) != 1 {
		t.Fatalf("JWT token requests = %d, want 1 (behaviour unchanged)", len(jwt.paths))
	}
}
