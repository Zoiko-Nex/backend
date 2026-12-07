// Package nexus is the anti-corruption layer for Nexus (MVNOC), the T-Mobile
// MVNO enablement platform. See architecture/idd/ZN-INT-IDD-001-nexus-mvnoc.md.
//
// This file handles authentication only: Nexus issues a bearer token from a
// username and password, valid for four hours, with no refresh-token endpoint.
// Re-login is the only way to renew.
//
// Nothing Nexus-shaped may leave this package (INT-ARC-002).
package nexus

import (
	"bytes"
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
	"strings"
	"sync"
	"time"

	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
)

// TokenLifetime is what MVNOC documents. It is a fallback only: when the token
// itself carries an exp claim, that wins, because the provider's own answer
// beats our assumption about it.
const TokenLifetime = 4 * time.Hour

// refreshMargin renews this far before expiry.
//
// It covers three things at once: clock skew between us and T-Mobile, the
// round-trip of a call that has already been dispatched with a token that was
// valid when it left, and one failed login attempt with time to spare. A token
// that expires mid-flight surfaces as a 401 from a provisioning call, which is
// indistinguishable from a credential problem at exactly the moment nobody wants
// that ambiguity.
const refreshMargin = 15 * time.Minute

// minTokenLifetime guards against a provider answer that would make the margin
// meaningless. If Nexus ever returned a token valid for ten minutes, subtracting
// fifteen would leave a token already considered expired and the cache would
// re-login on every single call.
const minTokenLifetime = 2 * time.Minute

var (
	// ErrNoCredential means no username/password material was resolved.
	ErrNoCredential = errors.New("nexus: no JWT_PASSWORD_GRANT credential resolved for this tenant")
	// ErrLoginRejected is a 4xx from the login endpoint: the credential is wrong,
	// expired or disabled. Not retryable.
	ErrLoginRejected = errors.New("nexus: login rejected")
	// ErrLoginUnavailable is a 5xx, timeout or transport failure. Retryable.
	ErrLoginUnavailable = errors.New("nexus: login endpoint unavailable")
	// ErrNoTokenInResponse means login succeeded but no bearer token could be
	// found in the body.
	ErrNoTokenInResponse = errors.New("nexus: login response carried no recognisable token")
)

// tokenKey identifies whose token a cache entry holds.
//
// Tenant is in the key and that is the whole point. Zoiko Mobile and DriverX
// Mobile hold separate MVNOC accounts on one shared connector, so a cache keyed
// on connector alone would hand one brand's token to the other's provisioning
// call — a cross-tenant action against a live subscriber, authenticated as the
// wrong partner. Environment is in the key for INT-LCM-010: a sandbox token must
// never authenticate production traffic.
type tokenKey struct {
	tenantID    string
	connectorID string
	environment string
}

// cachedToken is one tenant's bearer token and the point it stops being usable.
type cachedToken struct {
	token     string
	expiresAt time.Time
}

// CredentialResolver supplies the username and password for a tenant's account.
// It is the existing Vault-backed resolver; the path already includes the tenant.
type CredentialResolver interface {
	Resolve(ctx context.Context, vaultPath string) (*domcred.Credential, error)
}

// TokenProvider issues and caches Nexus bearer tokens per tenant.
//
// The zero value is not usable; construct with NewTokenProvider.
type TokenProvider struct {
	resolver CredentialResolver
	client   *http.Client
	logger   *slog.Logger
	now      func() time.Time

	mu     sync.Mutex
	tokens map[tokenKey]*cachedToken
	// inflight collapses concurrent logins for the same key. Without it, a burst
	// of calls arriving on a cold or just-expired cache would each perform its own
	// login — the classic stampede, and against an endpoint with an unknown rate
	// limit (ZN-INT-IDD-001 §9) that is how an integration gets itself throttled
	// on its first busy minute.
	inflight map[tokenKey]*loginCall
}

// loginCall is one in-progress login that other callers can wait on.
type loginCall struct {
	done  chan struct{}
	token string
	err   error
}

// NewTokenProvider builds a provider.
//
// client must be the egress-guarded client (repository/egress), not
// http.DefaultClient: the login URL comes from stored configuration and is an
// outbound destination like any other (INT-SEC-013).
func NewTokenProvider(resolver CredentialResolver, client *http.Client, logger *slog.Logger) *TokenProvider {
	if logger == nil {
		logger = slog.Default()
	}
	return &TokenProvider{
		resolver: resolver,
		client:   client,
		logger:   logger,
		now:      time.Now,
		tokens:   make(map[tokenKey]*cachedToken),
		inflight: make(map[tokenKey]*loginCall),
	}
}

// TokenRequest identifies which account a token is wanted for.
type TokenRequest struct {
	TenantID    string
	ConnectorID string
	Environment string
	// VaultPath is where this tenant's credential lives. Derived by the caller
	// via credential.VaultPathFor, never supplied by a request.
	VaultPath string
}

// Token returns a usable bearer token for the given account, logging in if the
// cached one is absent or close to expiry.
//
// It never returns a token it believes to be expired, and it never returns a
// token belonging to another tenant.
func (p *TokenProvider) Token(ctx context.Context, req TokenRequest) (string, error) {
	if req.TenantID == "" || req.ConnectorID == "" {
		return "", fmt.Errorf("%w: tenant and connector are required to scope a token", ErrNoCredential)
	}
	if req.Environment == "" {
		req.Environment = "PRODUCTION"
	}
	key := tokenKey{req.TenantID, req.ConnectorID, strings.ToUpper(req.Environment)}

	if token, ok := p.cached(key); ok {
		return token, nil
	}
	return p.loginOnce(ctx, key, req)
}

// Invalidate drops a cached token, so the next call logs in again — but only
// if the cached token is the one Nexus refused.
//
// Called when Nexus answers 401 on a business endpoint. A token can stop being
// accepted before its expiry — a revoked account, a provider-side rotation — and
// without this the cache would keep serving a dead token until its own clock ran
// out. The comparison matters because a 401 can arrive late, for a call that
// left with an older token after another call already logged in again; deleting
// whatever is cached would then discard the working token. An empty rejected
// token matches nothing.
func (p *TokenProvider) Invalidate(tenantID, connectorID, environment, rejected string) {
	if rejected == "" {
		return
	}
	if environment == "" {
		environment = "PRODUCTION"
	}
	key := tokenKey{tenantID, connectorID, strings.ToUpper(environment)}

	p.mu.Lock()
	if entry, ok := p.tokens[key]; ok && subtle.ConstantTimeCompare([]byte(entry.token), []byte(rejected)) == 1 {
		delete(p.tokens, key)
	}
	p.mu.Unlock()
}

func (p *TokenProvider) cached(key tokenKey) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()

	entry, ok := p.tokens[key]
	if !ok {
		return "", false
	}
	if !p.now().Before(entry.expiresAt) {
		// Expired. Removed rather than left to be overwritten, so a login failure
		// cannot leave a stale token behind for the next caller to use.
		delete(p.tokens, key)
		return "", false
	}
	return entry.token, true
}

// loginOnce performs a login, or waits for one already running for the same key.
func (p *TokenProvider) loginOnce(ctx context.Context, key tokenKey, req TokenRequest) (string, error) {
	p.mu.Lock()
	// Re-check under the lock: another goroutine may have completed a login
	// between the cache miss and here.
	if entry, ok := p.tokens[key]; ok && p.now().Before(entry.expiresAt) {
		token := entry.token
		p.mu.Unlock()
		return token, nil
	}
	if call, running := p.inflight[key]; running {
		p.mu.Unlock()
		select {
		case <-call.done:
			return call.token, call.err
		case <-ctx.Done():
			// The waiter gives up; the login continues for whoever else is waiting.
			return "", ctx.Err()
		}
	}

	call := &loginCall{done: make(chan struct{})}
	p.inflight[key] = call
	p.mu.Unlock()

	token, expiresAt, err := p.login(ctx, req)

	p.mu.Lock()
	if err == nil {
		p.tokens[key] = &cachedToken{token: token, expiresAt: expiresAt}
	}
	delete(p.inflight, key)
	p.mu.Unlock()

	call.token, call.err = token, err
	close(call.done)
	return token, err
}

// login exchanges the stored username and password for a bearer token.
func (p *TokenProvider) login(ctx context.Context, req TokenRequest) (string, time.Time, error) {
	cred, err := p.resolver.Resolve(ctx, req.VaultPath)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("%w: %v", ErrNoCredential, err)
	}
	if cred == nil || cred.Username == "" || cred.Password == "" || cred.LoginURL == "" {
		return "", time.Time{}, fmt.Errorf(
			"%w: username, password and login_url are all required", ErrNoCredential)
	}
	// Checked again here, not only at submission: a credential stored before
	// submission enforced it must still never send the password in clear.
	if u, err := url.Parse(cred.LoginURL); err != nil || u.Scheme != "https" || u.Host == "" {
		return "", time.Time{}, fmt.Errorf("%w: login_url must be an absolute https URL", ErrNoCredential)
	}

	body, err := json.Marshal(map[string]string{
		"username": cred.Username,
		"password": cred.Password,
	})
	if err != nil {
		return "", time.Time{}, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, cred.LoginURL, bytes.NewReader(body))
	if err != nil {
		return "", time.Time{}, fmt.Errorf("%w: %v", ErrLoginUnavailable, err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")

	resp, err := p.client.Do(httpReq)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("%w: %v", ErrLoginUnavailable, err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}()

	// Bounded read: an authentication response is small, and this endpoint is
	// reached before anything about the peer has been verified.
	payload, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return "", time.Time{}, fmt.Errorf("%w: reading login response: %v", ErrLoginUnavailable, err)
	}

	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		// fall through
	case resp.StatusCode >= 400 && resp.StatusCode < 500:
		// The body is not included in the error. It is a login response and could
		// echo the submitted username (INT-DPR-006).
		return "", time.Time{}, fmt.Errorf("%w: HTTP %d", ErrLoginRejected, resp.StatusCode)
	default:
		return "", time.Time{}, fmt.Errorf("%w: HTTP %d", ErrLoginUnavailable, resp.StatusCode)
	}

	token := extractToken(payload)
	if token == "" {
		return "", time.Time{}, ErrNoTokenInResponse
	}

	expiresAt := p.expiryFor(token)
	p.logger.InfoContext(ctx, "nexus token issued",
		slog.String("tenant_id", req.TenantID),
		slog.String("environment", req.Environment),
		slog.Time("expires_at", expiresAt))
	// The token itself is never logged, at any level.

	return token, expiresAt, nil
}

// expiryFor decides when to stop using a token.
//
// The token's own exp claim wins where it has one — the provider's answer beats
// the documented four hours, which is only what MVNOC says it currently does.
func (p *TokenProvider) expiryFor(token string) time.Time {
	now := p.now()

	usable := func(expiry time.Time) time.Time {
		withMargin := expiry.Add(-refreshMargin)
		if withMargin.Sub(now) < minTokenLifetime {
			// Either a very short-lived token or a clock disagreement. Hold it for
			// the floor rather than treating it as already expired, which would
			// re-login on every call.
			return now.Add(minTokenLifetime)
		}
		return withMargin
	}

	if exp, ok := jwtExpiry(token); ok {
		return usable(exp)
	}
	return usable(now.Add(TokenLifetime))
}

// extractToken finds the bearer token in a login response.
//
// Several key names are accepted deliberately. ZN-INT-IDD-001 records the login
// response shape as unverified: the integration was tested by observing "200
// Login Success", not by pinning the field name. Guessing one name and getting
// it wrong would fail as ErrNoTokenInResponse on the first real call.
//
// This is a documented temporary breadth, not a permanent one. Once the shape is
// confirmed it collapses to a single field, and the contract test in this package
// is where that gets pinned.
func extractToken(payload []byte) string {
	var body map[string]json.RawMessage
	if err := json.Unmarshal(payload, &body); err != nil {
		return ""
	}

	for _, key := range []string{"token", "access_token", "accessToken", "jwt", "id_token", "bearer_token"} {
		if raw, ok := body[key]; ok {
			var s string
			if err := json.Unmarshal(raw, &s); err == nil && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}

	// Some providers nest it one level, e.g. {"data":{"token":"..."}}.
	for _, key := range []string{"data", "result", "response"} {
		if raw, ok := body[key]; ok {
			if nested := extractToken(raw); nested != "" {
				return nested
			}
		}
	}
	return ""
}

// jwtExpiry reads the exp claim without verifying the signature.
//
// Not verifying is correct here and worth being explicit about: this is a token
// we were just handed by the issuer over TLS, and we are not making an
// authorization decision from it. We are only asking when to stop using it. The
// party that verifies this signature is Nexus.
func jwtExpiry(token string) (time.Time, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return time.Time{}, false
	}
	claims, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Time{}, false
	}
	var parsed struct {
		Exp int64 `json:"exp"`
	}
	if err := json.Unmarshal(claims, &parsed); err != nil || parsed.Exp <= 0 {
		return time.Time{}, false
	}
	return time.Unix(parsed.Exp, 0).UTC(), true
}

// Retryable reports whether a login failure is worth another attempt
// (INT-API-014/017). A rejected credential is deterministic: retrying it repeats
// the same answer and, on some providers, locks the account.
func Retryable(err error) bool {
	switch {
	case errors.Is(err, ErrLoginUnavailable):
		return true
	case errors.Is(err, ErrLoginRejected),
		errors.Is(err, ErrNoCredential),
		errors.Is(err, ErrNoTokenInResponse):
		return false
	default:
		return false
	}
}
