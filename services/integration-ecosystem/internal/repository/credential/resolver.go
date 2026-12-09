// Package credential contains the concrete credential backends behind
// domain/credential.Resolver.
//
// Two implementations:
//
//	vaultResolver — HashiCorp Vault KV v2 over HTTP. The production path.
//	envResolver   — reads from environment variables. Local development only,
//	                gated behind ALLOW_DEV_CREDENTIALS=true.
//
// New() picks between them and returns a resolver that fails closed if neither
// is configured, matching how config.Validate and NewJWTVerifier already behave
// in this service: no silent insecure default.
package credential

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
)

// New selects a credential backend from the environment.
func New(vaultAddr, vaultToken string, allowDev bool, httpClient *http.Client) (domcred.Resolver, error) {
	if vaultAddr != "" {
		if vaultToken == "" {
			return nil, fmt.Errorf("VAULT_ADDR is set but VAULT_TOKEN is empty")
		}
		if httpClient == nil {
			httpClient = &http.Client{Timeout: 5 * time.Second}
		}
		return &vaultResolver{
			addr:   strings.TrimRight(vaultAddr, "/"),
			token:  vaultToken,
			client: httpClient,
			cache:  make(map[string]cacheEntry),
			ttl:    5 * time.Minute,
		}, nil
	}
	if allowDev {
		return &envResolver{}, nil
	}
	return nil, domcred.ErrResolverUnavailable
}

// ─── Vault KV v2 ──────────────────────────────────────────────────────────────

type cacheEntry struct {
	cred *domcred.Credential
	at   time.Time
}

type vaultResolver struct {
	addr   string
	token  string
	client *http.Client

	mu    sync.RWMutex
	cache map[string]cacheEntry
	ttl   time.Duration
}

func (v *vaultResolver) Name() string { return "vault" }

// permissionDenied turns Vault's 403 into an error that names the cause.
//
// The connector token is scoped to a path prefix (zoikonex/data/connectors/* and
// zoikonex/metadata/connectors/*), so a credential stored anywhere else is a 403,
// not a 404 — the secret may well exist and simply sit outside the policy. Those
// two are diagnosed completely differently, and "returned status 403" sends the
// reader looking for a missing secret instead of a path prefix that does not
// match the token's policy.
func permissionDenied(op, vaultPath string) error {
	mount, rest, _ := strings.Cut(strings.TrimLeft(vaultPath, "/"), "/")
	return fmt.Errorf(
		"vault %s %s: 403 permission denied — the token's policy does not cover %s/%s. "+
			"The connector token is scoped to a path prefix; check that vault_credential_path "+
			"on this connector sits inside it",
		op, vaultPath, mount, rest)
}

func (v *vaultResolver) Resolve(ctx context.Context, vaultPath string) (*domcred.Credential, error) {
	vaultPath = strings.TrimSpace(vaultPath)
	if vaultPath == "" {
		return nil, domcred.ErrNotFound
	}

	v.mu.RLock()
	if e, ok := v.cache[vaultPath]; ok && time.Since(e.at) < v.ttl {
		v.mu.RUnlock()
		return e.cred, nil
	}
	v.mu.RUnlock()

	// KV v2 reads go through /v1/<mount>/data/<path>. Connector rows store the
	// logical path ("zoikonex/tax/suretax"), so the mount is split off the front
	// and "data" inserted — getting this wrong is the classic KV v2 404.
	mount, rest, found := strings.Cut(strings.TrimLeft(vaultPath, "/"), "/")
	if !found {
		return nil, fmt.Errorf("vault path %q must be <mount>/<path>", vaultPath)
	}
	url := fmt.Sprintf("%s/v1/%s/data/%s", v.addr, mount, rest)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Vault-Token", v.token)

	resp, err := v.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("vault read %s: %w", vaultPath, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		return nil, domcred.ErrNotFound
	}
	if resp.StatusCode == http.StatusForbidden {
		return nil, permissionDenied("read", vaultPath)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("vault read %s returned status %d", vaultPath, resp.StatusCode)
	}

	var body struct {
		Data struct {
			Data map[string]string `json:"data"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("decode vault response for %s: %w", vaultPath, err)
	}
	if len(body.Data.Data) == 0 {
		return nil, domcred.ErrNotFound
	}

	cred := credFromMap(body.Data.Data)
	v.mu.Lock()
	v.cache[vaultPath] = cacheEntry{cred: cred, at: time.Now()}
	v.mu.Unlock()
	return cred, nil
}

// ─── Vault writes (ED-2026-08 §4.4) ───────────────────────────────────────────

// NewWriter returns a credential Writer, or nil when no Vault backend is
// configured.
//
// Deliberately Vault-only: §4.4 says TENANT_MANAGED credentials "must use the
// locked v3.0 secrets/KMS/HSM architecture" and that this directive "does not
// create a competing key hierarchy". Falling back to storing submitted secrets in
// Postgres — even sealed — would be exactly that competing hierarchy, so without
// Vault the submission endpoint reports 503 instead.
func NewWriter(vaultAddr, vaultToken string, httpClient *http.Client) domcred.Writer {
	if vaultAddr == "" || vaultToken == "" {
		return nil
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 5 * time.Second}
	}
	return &vaultResolver{
		addr:   strings.TrimRight(vaultAddr, "/"),
		token:  vaultToken,
		client: httpClient,
		cache:  make(map[string]cacheEntry),
		ttl:    5 * time.Minute,
	}
}

// Write stores material at a KV v2 path.
func (v *vaultResolver) Write(ctx context.Context, vaultPath string, c *domcred.Credential) error {
	mount, rest, found := strings.Cut(strings.TrimLeft(vaultPath, "/"), "/")
	if !found {
		return fmt.Errorf("vault path %q must be <mount>/<path>", vaultPath)
	}

	body := map[string]any{"data": credToMap(c)}
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}

	url := fmt.Sprintf("%s/v1/%s/data/%s", v.addr, mount, rest)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("X-Vault-Token", v.token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := v.client.Do(req)
	if err != nil {
		return fmt.Errorf("vault write %s: %w", vaultPath, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusForbidden {
		return permissionDenied("write", vaultPath)
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		// The response body may echo the request, so it is not included in the
		// error — that would put the secret in a log line.
		return fmt.Errorf("vault write %s returned status %d", vaultPath, resp.StatusCode)
	}

	// A stale cached read would otherwise keep serving the previous secret for up
	// to the TTL after a rotation.
	v.mu.Lock()
	delete(v.cache, vaultPath)
	v.mu.Unlock()
	return nil
}

// Delete removes material, for revocation. KV v2 metadata deletion removes all
// versions — a soft "delete latest version" would leave the secret recoverable,
// which is not revocation.
func (v *vaultResolver) Delete(ctx context.Context, vaultPath string) error {
	mount, rest, found := strings.Cut(strings.TrimLeft(vaultPath, "/"), "/")
	if !found {
		return fmt.Errorf("vault path %q must be <mount>/<path>", vaultPath)
	}
	url := fmt.Sprintf("%s/v1/%s/metadata/%s", v.addr, mount, rest)
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-Vault-Token", v.token)

	resp, err := v.client.Do(req)
	if err != nil {
		return fmt.Errorf("vault delete %s: %w", vaultPath, err)
	}
	defer func() { _ = resp.Body.Close() }()
	// Revocation needs the "delete" capability on zoikonex/metadata/connectors/*,
	// which is separate from the read/list the resolver uses. A token granted only
	// read/list on metadata reads credentials perfectly well and then fails here —
	// so a connector looks revocable right up to the moment someone tries it.
	if resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf(
			"vault delete %s: 403 permission denied — revocation deletes KV v2 metadata, "+
				"which needs the \"delete\" capability on the metadata path. A token with only "+
				"read/list on metadata can resolve credentials but cannot revoke them",
			vaultPath)
	}
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK &&
		resp.StatusCode != http.StatusNotFound {
		return fmt.Errorf("vault delete %s returned status %d", vaultPath, resp.StatusCode)
	}

	v.mu.Lock()
	delete(v.cache, vaultPath)
	v.mu.Unlock()
	return nil
}

// credToMap is the inverse of credFromMap, so the two stay symmetrical.
func credToMap(c *domcred.Credential) map[string]string {
	out := map[string]string{}
	set := func(k, val string) {
		if val != "" {
			out[k] = val
		}
	}
	set("value", c.Value)
	set("header_name", c.HeaderName)
	set("scheme", c.Scheme)
	set("client_id", c.ClientID)
	set("client_secret", c.ClientSecret)
	set("token_url", c.TokenURL)
	set("scope", c.Scope)
	set("client_cert", c.ClientCert)
	set("client_key", c.ClientKey)
	set("username", c.Username)
	set("password", c.Password)
	set("login_url", c.LoginURL)
	return out
}

// ─── Environment (dev only) ───────────────────────────────────────────────────

type envResolver struct{}

func (e *envResolver) Name() string { return "env(dev)" }

// Resolve maps a vault path to an env var name by upper-casing it and replacing
// every non-alphanumeric character with an underscore, prefixed with
// ZX_CRED_. So "zoikonex/tax/suretax" reads ZX_CRED_ZOIKONEX_TAX_SURETAX.
//
// The value may be either a bare secret or a JSON object with the same keys the
// Vault backend understands, so a developer can exercise the OAuth2 path locally.
func (e *envResolver) Resolve(_ context.Context, vaultPath string) (*domcred.Credential, error) {
	key := envKeyFor(vaultPath)
	raw := os.Getenv(key)
	if raw == "" {
		return nil, fmt.Errorf("%w (dev resolver looked for %s)", domcred.ErrNotFound, key)
	}
	if strings.HasPrefix(strings.TrimSpace(raw), "{") {
		var m map[string]string
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			return nil, fmt.Errorf("%s is not valid JSON: %w", key, err)
		}
		return credFromMap(m), nil
	}
	return &domcred.Credential{Value: raw}, nil
}

func envKeyFor(vaultPath string) string {
	var b strings.Builder
	b.WriteString("ZX_CRED_")
	for _, r := range strings.ToUpper(strings.Trim(vaultPath, "/")) {
		switch {
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	return b.String()
}

// credFromMap is shared by both backends so the secret key names are identical
// whichever one is in use.
func credFromMap(m map[string]string) *domcred.Credential {
	pickFrom := func(keys ...string) (string, string) {
		for _, k := range keys {
			if v, ok := m[k]; ok && v != "" {
				return v, k
			}
		}
		return "", ""
	}
	pick := func(keys ...string) string {
		v, _ := pickFrom(keys...)
		return v
	}
	// Which key Value came from is kept, so a consumer that must not accept a
	// legacy alias (BT's apigw-client-id) can tell.
	value, valueKey := pickFrom(domcred.ValueKeyCanonical, "api_key", "secret", "token")
	return &domcred.Credential{
		Value:        value,
		ValueKey:     valueKey,
		HeaderName:   pick("header_name", "header"),
		Scheme:       pick("scheme"),
		ClientID:     pick("client_id"),
		ClientSecret: pick("client_secret"),
		TokenURL:     pick("token_url"),
		Scope:        pick("scope"),
		ClientCert:   pick("client_cert"),
		ClientKey:    pick("client_key"),
		Username:     pick("username", "user"),
		Password:     pick("password", "pass"),
		LoginURL:     pick("login_url"),
	}
}
