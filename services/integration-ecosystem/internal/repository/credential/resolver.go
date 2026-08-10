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
	pick := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := m[k]; ok && v != "" {
				return v
			}
		}
		return ""
	}
	return &domcred.Credential{
		Value:        pick("value", "api_key", "secret", "token"),
		HeaderName:   pick("header_name", "header"),
		Scheme:       pick("scheme"),
		ClientID:     pick("client_id"),
		ClientSecret: pick("client_secret"),
		TokenURL:     pick("token_url"),
		Scope:        pick("scope"),
		ClientCert:   pick("client_cert"),
		ClientKey:    pick("client_key"),
	}
}
