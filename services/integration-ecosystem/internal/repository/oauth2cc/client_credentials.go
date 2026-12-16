// Package oauth2cc issues and caches OAuth 2.0 client-credentials bearer tokens
// (RFC 6749 §4.4) for OAUTH2_CLIENT_CREDENTIALS connectors.
//
// It is provider-neutral on purpose. Nothing here names a supplier, a token
// endpoint or a credential: the token URL, client id, client secret and scope
// come from the connector's Vault credential (domain/credential), and the
// provider host they may be sent to comes from the connector's base_url. A
// provider whose token endpoint departs from RFC 6749 needs its own source, not
// a special case in this one.
//
// Secrets discipline: the client secret and every access token stay inside this
// package. No log line, error or returned value carries either, and the token
// endpoint's response body is never echoed — it is the one place a token is
// guaranteed to appear.
package oauth2cc

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"zoikonex/integration-ecosystem/internal/domain/connector"
	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
	domonb "zoikonex/integration-ecosystem/internal/domain/onboarding"
)

const (
	// DefaultRefreshMargin renews a token this long before it expires. It
	// absorbs clock skew and the round trip of a call dispatched with a token
	// that was valid when it left.
	DefaultRefreshMargin = 5 * time.Minute
	// DefaultLoginTimeout bounds one token request. The login runs detached
	// from any single caller (several may be waiting on it), so it needs a
	// deadline of its own.
	DefaultLoginTimeout = 15 * time.Second

	// fallbackLifetime is assumed when the response has no expires_in. RFC 6749
	// makes the field RECOMMENDED, not required; a short assumption costs an
	// extra login, a long one costs 401s.
	fallbackLifetime = 5 * time.Minute
	// maxLifetime caps an implausible expires_in, so one bad answer cannot pin
	// a token in the cache for a year.
	maxLifetime = 24 * time.Hour
	// maxResponseBytes bounds the token response read.
	maxResponseBytes = 64 << 10
)

var (
	// ErrNoCredential: the credential could not be resolved, or lacks the
	// client id, client secret or token URL. Not retryable.
	ErrNoCredential = errors.New("oauth2: no usable OAUTH2_CLIENT_CREDENTIALS credential")
	// ErrTokenURLRefused: the token URL is not an absolute https URL on the
	// connector's provider host, so the client secret is not sent. Not
	// retryable — it is configuration.
	ErrTokenURLRefused = errors.New("oauth2: token_url refused")
	// ErrTokenRejected: the token endpoint answered 3xx or 4xx — wrong, revoked
	// or unauthorised client, or a redirect we will not follow. Not retryable.
	ErrTokenRejected = errors.New("oauth2: token request rejected")
	// ErrTokenUnavailable: transport failure, timeout or 5xx. Retryable.
	ErrTokenUnavailable = errors.New("oauth2: token endpoint unavailable")
	// ErrInvalidTokenResponse: 2xx without a usable bearer token. Not retryable.
	ErrInvalidTokenResponse = errors.New("oauth2: token response is not a usable bearer token")
)

// Retryable reports whether a token failure is worth another attempt.
func Retryable(err error) bool { return errors.Is(err, ErrTokenUnavailable) }

// Options tunes the provider. Zero values take the defaults.
type Options struct {
	// RefreshMargin renews a token this long before its expiry. Never allowed
	// to consume more than half a token's lifetime (see usableUntil).
	RefreshMargin time.Duration
	// LoginTimeout bounds one token request.
	LoginTimeout time.Duration
}

// CredentialResolver supplies a connector's credential. It is the existing
// Vault-backed resolver; the path already identifies tenant and connector.
type CredentialResolver interface {
	Resolve(ctx context.Context, vaultPath string) (*domcred.Credential, error)
}

// TokenRequest identifies whose token is wanted and where it may come from.
type TokenRequest struct {
	TenantID    string
	ConnectorID string
	// Environment separates sandbox from production tokens (INT-LCM-010).
	// Empty means PRODUCTION.
	Environment string
	// VaultPath is the credential location, derived by the caller with
	// credential.VaultPathFor — never taken from a request.
	VaultPath string
	// ProviderBaseURL is the connector's registered base_url. The token URL
	// must be on the same host, so a tampered credential cannot send the
	// client secret anywhere else.
	ProviderBaseURL string
}

// tokenKey is the cache identity. Tenant is in it because two brands can share
// one connector with separate provider accounts; environment because a sandbox
// token must never authenticate production traffic.
type tokenKey struct {
	tenantID    string
	connectorID string
	environment string
}

type cachedToken struct {
	token string
	// refreshAt is when the token stops being handed out: its expiry minus the
	// refresh margin.
	refreshAt time.Time
}

// loginCall is one token request that concurrent callers share.
type loginCall struct {
	done  chan struct{}
	token string
	err   error
}

// TokenProvider issues and caches client-credentials tokens per
// tenant, connector and environment. Construct with NewTokenProvider.
type TokenProvider struct {
	resolver CredentialResolver
	client   *http.Client
	logger   *slog.Logger
	opts     Options
	now      func() time.Time

	mu       sync.Mutex
	tokens   map[tokenKey]cachedToken
	inflight map[tokenKey]*loginCall
}

// NewTokenProvider builds a provider.
//
// client should be the egress-guarded client (repository/egress): the token URL
// is stored configuration and an outbound destination like any other. Whatever
// client is given, redirects are never followed — following one would carry the
// client secret to a host nobody validated.
func NewTokenProvider(resolver CredentialResolver, client *http.Client, logger *slog.Logger, opts Options) *TokenProvider {
	if logger == nil {
		logger = slog.Default()
	}
	if client == nil {
		client = &http.Client{}
	}
	noRedirect := *client
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if opts.RefreshMargin <= 0 {
		opts.RefreshMargin = DefaultRefreshMargin
	}
	if opts.LoginTimeout <= 0 {
		opts.LoginTimeout = DefaultLoginTimeout
	}
	return &TokenProvider{
		resolver: resolver,
		client:   &noRedirect,
		logger:   logger,
		opts:     opts,
		now:      time.Now,
		tokens:   make(map[tokenKey]cachedToken),
		inflight: make(map[tokenKey]*loginCall),
	}
}

func keyFor(tenantID, connectorID, environment string) tokenKey {
	env := strings.ToUpper(strings.TrimSpace(environment))
	if env == "" {
		env = domonb.EnvProduction
	}
	return tokenKey{tenantID: tenantID, connectorID: connectorID, environment: env}
}

// Token returns a bearer token for the account, requesting one when none is
// cached or the cached one has reached its refresh point.
//
// Concurrent callers for the same key share one token request. The request is
// detached from the caller that started it, so one caller giving up does not
// fail the others; each caller still stops waiting when its own context ends.
func (p *TokenProvider) Token(ctx context.Context, req TokenRequest) (string, error) {
	if strings.TrimSpace(req.TenantID) == "" || strings.TrimSpace(req.ConnectorID) == "" {
		return "", fmt.Errorf("%w: tenant and connector are required to scope a token", ErrNoCredential)
	}
	key := keyFor(req.TenantID, req.ConnectorID, req.Environment)

	p.mu.Lock()
	if entry, ok := p.tokens[key]; ok {
		if p.now().Before(entry.refreshAt) {
			p.mu.Unlock()
			return entry.token, nil
		}
		// Past its refresh point: dropped, so a failed renewal cannot leave it
		// behind for the next caller.
		delete(p.tokens, key)
	}
	call, running := p.inflight[key]
	if !running {
		call = &loginCall{done: make(chan struct{})}
		p.inflight[key] = call
		go p.run(context.WithoutCancel(ctx), key, req, call)
	}
	p.mu.Unlock()

	select {
	case <-call.done:
		return call.token, call.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// Invalidate drops the cached token for the key, but only if it is the token
// the provider refused, so the next Token call requests a new one. Called after
// the provider answered 401 to a business call.
//
// Comparing against the refused token matters under concurrency: a 401 can
// arrive late for a call that left with an older token, after another call has
// already renewed it. Deleting unconditionally would then throw away a working
// token and force a needless token request. An empty rejected token matches
// nothing.
func (p *TokenProvider) Invalidate(tenantID, connectorID, environment, rejected string) {
	if rejected == "" {
		return
	}
	key := keyFor(tenantID, connectorID, environment)
	p.mu.Lock()
	if entry, ok := p.tokens[key]; ok && subtle.ConstantTimeCompare([]byte(entry.token), []byte(rejected)) == 1 {
		delete(p.tokens, key)
	}
	p.mu.Unlock()
}

func (p *TokenProvider) run(ctx context.Context, key tokenKey, req TokenRequest, call *loginCall) {
	ctx, cancel := context.WithTimeout(ctx, p.opts.LoginTimeout)
	defer cancel()

	token, refreshAt, err := p.login(ctx, req)

	p.mu.Lock()
	if err == nil {
		p.tokens[key] = cachedToken{token: token, refreshAt: refreshAt}
	}
	delete(p.inflight, key)
	p.mu.Unlock()

	call.token, call.err = token, err
	close(call.done)
}

// login performs one client-credentials token request.
func (p *TokenProvider) login(ctx context.Context, req TokenRequest) (string, time.Time, error) {
	cred, err := p.resolver.Resolve(ctx, req.VaultPath)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("%w: credential resolution failed: %v", ErrNoCredential, err)
	}
	if cred == nil || strings.TrimSpace(cred.ClientID) == "" || strings.TrimSpace(cred.ClientSecret) == "" ||
		strings.TrimSpace(cred.TokenURL) == "" {
		return "", time.Time{}, fmt.Errorf("%w: client_id, client_secret and token_url are all required", ErrNoCredential)
	}
	tokenURL, err := CheckTokenURL(cred.TokenURL, req.ProviderBaseURL)
	if err != nil {
		return "", time.Time{}, err
	}

	// RFC 6749 §2.3.1: HTTP Basic is the client authentication every server
	// must support; id and secret are form-encoded before base64. Some
	// providers (Transatel, whose docs and our earlier live integration send
	// base64(id:secret) as typed) do not decode that form, so an id or secret
	// with a character the encoding changes (! % @ + / = and others) is
	// refused as invalid_client. Only then, and only once, the request is
	// repeated with the values exactly as typed. Nothing changes for a
	// credential the encoding leaves alone, or for a provider that accepts the
	// encoded form.
	encoded := url.QueryEscape(cred.ClientID) + ":" + url.QueryEscape(cred.ClientSecret)
	asTyped := cred.ClientID + ":" + cred.ClientSecret
	status, payload, requestedAt, err := p.requestToken(ctx, tokenURL, cred.Scope, encoded)
	if err != nil {
		return "", time.Time{}, err
	}
	if status == http.StatusUnauthorized && encoded != asTyped && oauthErrorCode(payload) == "invalid_client" {
		status, payload, requestedAt, err = p.requestToken(ctx, tokenURL, cred.Scope, asTyped)
		if err != nil {
			return "", time.Time{}, err
		}
	}
	switch {
	case status >= 200 && status < 300:
	case status >= 300 && status < 400:
		return "", time.Time{}, fmt.Errorf("%w: HTTP %d (redirects are not followed)", ErrTokenRejected, status)
	case status >= 400 && status < 500:
		// Only the RFC 6749 §5.2 error code is surfaced, and only when it looks
		// like one. error_description and the rest of the body are free text a
		// server may fill with the submitted client id.
		if code := oauthErrorCode(payload); code != "" {
			return "", time.Time{}, fmt.Errorf("%w: HTTP %d (%s)", ErrTokenRejected, status, code)
		}
		return "", time.Time{}, fmt.Errorf("%w: HTTP %d", ErrTokenRejected, status)
	default:
		return "", time.Time{}, fmt.Errorf("%w: HTTP %d", ErrTokenUnavailable, status)
	}

	token, lifetime, err := parseTokenResponse(payload)
	if err != nil {
		return "", time.Time{}, err
	}
	refreshAt := usableUntil(requestedAt, lifetime, p.opts.RefreshMargin)

	// Neither the token nor any part of the credential is logged, at any level.
	p.logger.InfoContext(ctx, "oauth2 client-credentials token issued",
		slog.String("tenant_id", req.TenantID),
		slog.String("connector_id", req.ConnectorID),
		slog.String("environment", strings.ToUpper(req.Environment)),
		slog.Int64("lifetime_seconds", int64(lifetime/time.Second)),
		slog.Time("refresh_at", refreshAt))
	return token, refreshAt, nil
}

// requestToken sends one token request with the given Basic credentials and
// returns the status and body. Neither the credentials nor the body are logged.
func (p *TokenProvider) requestToken(ctx context.Context, tokenURL *url.URL, scope, basic string) (int, []byte, time.Time, error) {
	form := url.Values{"grant_type": {"client_credentials"}}
	if s := strings.TrimSpace(scope); s != "" {
		form.Set("scope", s)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL.String(), strings.NewReader(form.Encode()))
	if err != nil {
		return 0, nil, time.Time{}, fmt.Errorf("%w: building the token request failed", ErrTokenUnavailable)
	}
	httpReq.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(basic)))
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	httpReq.Header.Set("Accept", "application/json")

	requestedAt := p.now()
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return 0, nil, time.Time{}, fmt.Errorf("%w: %s", ErrTokenUnavailable, transportReason(err))
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes))
		_ = resp.Body.Close()
	}()
	payload, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return 0, nil, time.Time{}, fmt.Errorf("%w: reading the token response failed", ErrTokenUnavailable)
	}
	return resp.StatusCode, payload, requestedAt, nil
}

// usableUntil is when to stop handing out a token: expiry minus the margin,
// measured from when the request was sent (the server's clock started no
// earlier). The margin never takes more than half the lifetime, so a
// short-lived token is still reused instead of being requested on every call —
// and a token is never held past its real expiry.
func usableUntil(requestedAt time.Time, lifetime, margin time.Duration) time.Time {
	usable := lifetime - margin
	if usable < lifetime/2 {
		usable = lifetime / 2
	}
	return requestedAt.Add(usable)
}

// CheckTokenURL validates where the client secret is about to be sent: an
// absolute https URL, without embedded credentials, on the same host as the
// connector's base_url. The comparison is on host name; the port may differ.
func CheckTokenURL(rawTokenURL, providerBaseURL string) (*url.URL, error) {
	tok, err := url.Parse(strings.TrimSpace(rawTokenURL))
	if err != nil || !tok.IsAbs() || tok.Hostname() == "" {
		return nil, fmt.Errorf("%w: not an absolute URL", ErrTokenURLRefused)
	}
	if !strings.EqualFold(tok.Scheme, "https") {
		return nil, fmt.Errorf("%w: scheme must be https", ErrTokenURLRefused)
	}
	if tok.User != nil {
		return nil, fmt.Errorf("%w: credentials embedded in the URL are not allowed", ErrTokenURLRefused)
	}
	base, err := url.Parse(strings.TrimSpace(providerBaseURL))
	if err != nil || base.Hostname() == "" {
		return nil, fmt.Errorf("%w: the connector has no provider host to match", ErrTokenURLRefused)
	}
	if !sameHost(tok.Hostname(), base.Hostname()) {
		return nil, fmt.Errorf("%w: host does not match the connector's provider host", ErrTokenURLRefused)
	}
	tok.Fragment = ""
	return tok, nil
}

func sameHost(a, b string) bool {
	return strings.EqualFold(strings.TrimSuffix(a, "."), strings.TrimSuffix(b, "."))
}

// tokenRe is the RFC 6750 b64token alphabet. Anything else in an access token
// is refused rather than placed in an Authorization header.
var tokenRe = regexp.MustCompile(`^[A-Za-z0-9\-._~+/]+=*$`)

// parseTokenResponse reads an RFC 6749 §5.1 response: access_token, token_type
// (Bearer, case-insensitive) and expires_in (seconds; a numeric string is
// accepted because some gateways send one).
func parseTokenResponse(payload []byte) (string, time.Duration, error) {
	var body struct {
		AccessToken string          `json:"access_token"`
		TokenType   string          `json:"token_type"`
		ExpiresIn   json.RawMessage `json:"expires_in"`
	}
	if err := json.Unmarshal(payload, &body); err != nil {
		return "", 0, fmt.Errorf("%w: not a JSON object", ErrInvalidTokenResponse)
	}
	token := strings.TrimSpace(body.AccessToken)
	if token == "" {
		return "", 0, fmt.Errorf("%w: no access_token", ErrInvalidTokenResponse)
	}
	if !tokenRe.MatchString(token) {
		return "", 0, fmt.Errorf("%w: access_token has characters a bearer token cannot", ErrInvalidTokenResponse)
	}
	// RFC 6749 requires token_type. Absent is tolerated; anything other than
	// Bearer is not, because the gateway only knows how to send a bearer token.
	if tt := strings.TrimSpace(body.TokenType); tt != "" && !strings.EqualFold(tt, "bearer") {
		return "", 0, fmt.Errorf("%w: token_type %q is not Bearer", ErrInvalidTokenResponse, safeLabel(tt))
	}

	lifetime := fallbackLifetime
	if raw := strings.TrimSpace(string(body.ExpiresIn)); raw != "" && raw != "null" {
		secs, err := strconv.ParseInt(strings.Trim(raw, `"`), 10, 64)
		if err != nil || secs <= 0 {
			return "", 0, fmt.Errorf("%w: expires_in is not a positive number of seconds", ErrInvalidTokenResponse)
		}
		lifetime = time.Duration(secs) * time.Second
		if secs > int64(maxLifetime/time.Second) {
			lifetime = maxLifetime
		}
	}
	return token, lifetime, nil
}

var oauthErrorRe = regexp.MustCompile(`^[a-z_]{1,64}$`)

// oauthErrorCode returns the RFC 6749 §5.2 "error" value when it is a plain
// code such as invalid_client, and "" otherwise.
func oauthErrorCode(payload []byte) string {
	var body struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(payload, &body) != nil || !oauthErrorRe.MatchString(body.Error) {
		return ""
	}
	return body.Error
}

// safeLabel bounds a provider-supplied label before it goes into an error.
func safeLabel(s string) string {
	if len(s) > 32 || !oauthErrorRe.MatchString(strings.ToLower(s)) {
		return "unrecognised"
	}
	return s
}

// transportReason describes a transport failure without the request URL, which
// *url.Error would otherwise repeat in full.
func transportReason(err error) string {
	var uerr *url.Error
	if errors.As(err, &uerr) {
		if uerr.Timeout() {
			return "timeout"
		}
		err = uerr.Err
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	if errors.Is(err, context.Canceled) {
		return "cancelled"
	}
	return err.Error()
}

// GatewayTokens adapts TokenProvider to the invocation gateway's TokenSource
// for OAUTH2_CLIENT_CREDENTIALS connectors.
//
// The gateway resolves the connector's production credential path
// (connectors.vault_credential_path), so tokens are cached under PRODUCTION —
// the same convention the JWT_PASSWORD_GRANT source uses. Any other path is
// refused rather than cached under that key: a sandbox credential
// (connectors.sandbox_vault_path) must never produce a token that production
// calls would then reuse.
type GatewayTokens struct {
	Provider *TokenProvider
}

// ErrNotProductionCredential: the gateway asked for a token from a Vault path
// other than the connector's production credential path.
var ErrNotProductionCredential = fmt.Errorf("%w: the vault path is not the connector's production credential path", ErrNoCredential)

// Token returns a cached or freshly issued token for the connector.
func (g GatewayTokens) Token(ctx context.Context, conn *connector.Connector, vaultPath string) (string, error) {
	if vaultPath == "" || vaultPath != conn.VaultCredentialPath {
		return "", ErrNotProductionCredential
	}
	return g.Provider.Token(ctx, TokenRequest{
		TenantID:        conn.TenantID,
		ConnectorID:     conn.ConnectorID,
		Environment:     domonb.EnvProduction,
		VaultPath:       vaultPath,
		ProviderBaseURL: conn.BaseURL,
	})
}

// Invalidate drops the connector's cached token if it is the one the provider
// refused.
func (g GatewayTokens) Invalidate(conn *connector.Connector, rejected string) {
	g.Provider.Invalidate(conn.TenantID, conn.ConnectorID, domonb.EnvProduction, rejected)
}
