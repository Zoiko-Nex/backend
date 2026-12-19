// Package credential defines how a connector's stored vault PATH becomes a usable
// secret at call time.
//
// The schema comment on integration.connectors is explicit: credentials live in
// Vault, only the path goes in the database. Until now nothing consumed that path
// — this port is what closes the gap. Keeping it an interface means the
// invocation layer never learns whether the secret came from Vault, from a
// KMS-backed store, or (in local dev only) from an environment variable.
package credential

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

var (
	// ErrNotFound — the path resolved but held no secret. Treated as a
	// misconfiguration, never as an empty credential: calling a provider
	// unauthenticated tends to produce confusing 4xx rather than a clear failure.
	ErrNotFound = errors.New("no credential found at the configured vault path")
	// ErrResolverUnavailable — no credential backend is configured. The
	// invocation layer fails closed on this.
	ErrResolverUnavailable = errors.New("no credential resolver configured (set VAULT_ADDR, or ALLOW_DEV_CREDENTIALS=true for local dev)")
)

// Credential is the resolved secret material for one connector.
//
// Which fields are populated depends on the connector's auth_type:
//
//	API_KEY                   — Value, and optionally HeaderName
//	OAUTH2_CLIENT_CREDENTIALS — ClientID, ClientSecret, TokenURL, Scope
//	HMAC                      — Value (the shared signing secret)
//	MTLS                      — ClientCert, ClientKey
//	JWT_PASSWORD_GRANT        — Username, Password, LoginURL
//	SSH_PASSWORD              — Username, Password (SFTP)
type Credential struct {
	// Value is the API key or HMAC shared secret.
	Value string
	// ValueKey is the stored key Value was read from: ValueKeyCanonical, or a
	// legacy alias ("api_key", "secret", "token"). Empty when the backend
	// cannot say. It is provenance, not material, and is never written.
	ValueKey string
	// HeaderName overrides the default header an API key is sent in.
	HeaderName string
	// Scheme prefixes an API key value, e.g. "Bearer".
	Scheme string

	ClientID     string
	ClientSecret string
	TokenURL     string
	Scope        string

	ClientCert string
	ClientKey  string

	// JWT_PASSWORD_GRANT. The Password is the stored secret; the bearer token is
	// derived from it at runtime and never persisted.
	Username string
	Password string
	LoginURL string
}

// ValueKeyCanonical is the stored key onboarding writes Value under.
const ValueKeyCanonical = "value"

// Resolver fetches credential material for a vault path.
type Resolver interface {
	Resolve(ctx context.Context, vaultPath string) (*Credential, error)
	// Name identifies the backend in logs and health output.
	Name() string
}

// Writer stores credential material. Separate from Resolver on purpose: the
// invocation path needs read access and must never be able to overwrite a
// secret, so it is given only a Resolver.
//
// ED-2026-08 §4.4 requires credential entry through an authenticated, authorized,
// audited API. This is the port behind that endpoint. There is deliberately no
// method to read a secret back out — the service writes it and forgets it, and
// only metadata is ever exposed afterwards.
type Writer interface {
	// Write stores material at vaultPath, replacing whatever is there.
	Write(ctx context.Context, vaultPath string, c *Credential) error
	// Delete removes material, for revocation.
	Delete(ctx context.Context, vaultPath string) error
	Name() string
}

// Material is the caller-supplied secret for one submission. It exists only for
// the lifetime of the request: it is written to the Writer and then discarded,
// never persisted by this service and never logged.
//
// Field use by credential type mirrors Credential:
//
//	API_KEY                   — Value (+ optional HeaderName, Scheme)
//	OAUTH2_CLIENT_CREDENTIALS — ClientID, ClientSecret, TokenURL, Scope
//	HMAC                      — Value (shared signing secret)
//	MTLS                      — ClientCert, ClientKey
//	JWT_PASSWORD_GRANT        — Username, Password, LoginURL
//	SSH_PASSWORD              — Username, Password (SFTP)
type Material struct {
	Value        string
	HeaderName   string
	Scheme       string
	ClientID     string
	ClientSecret string
	TokenURL     string
	Scope        string
	ClientCert   string
	ClientKey    string
	// Username, Password and LoginURL back JWT_PASSWORD_GRANT. They are separate
	// fields rather than reusing ClientID/ClientSecret/TokenURL, because a
	// username is not a client id: the registry should describe the mechanism the
	// adapter actually speaks.
	Username string
	Password string
	LoginURL string
}

// PrimarySecret returns the field that identifies this credential, for
// fingerprinting and for the display hint. Never returned to a caller.
func (m Material) PrimarySecret() string {
	if m.Value != "" {
		return m.Value
	}
	if m.ClientSecret != "" {
		return m.ClientSecret
	}
	// Before ClientKey: a JWT_PASSWORD_GRANT credential has no Value and no
	// ClientSecret, so without this the fingerprint and the display hint would
	// both be computed over an empty string and every such credential would
	// fingerprint identically.
	if m.Password != "" {
		return m.Password
	}
	return m.ClientKey
}

// HintSecret is the secret a credential's display hint may be taken from.
// For OAUTH2_CLIENT_CREDENTIALS it is the client secret, never Value: an
// OAuth2 credential's Value is supplementary material (BT's apigw-client-id),
// which must not appear in a hint or stand in for the client secret. Every
// other type keeps PrimarySecret.
func (m Material) HintSecret(credentialType string) string {
	if credentialType == "OAUTH2_CLIENT_CREDENTIALS" {
		return m.ClientSecret
	}
	return m.PrimarySecret()
}

// FingerprintFor is the stored, non-reversible fingerprint of the material.
//
// It is Fingerprint(HintSecret) for every credential that holds a single
// secret, so existing fingerprints are unchanged. An OAuth2 credential that
// also holds a Value is fingerprinted over the client id, the client secret
// and the Value together, so rotating any one of them changes it. Fields are
// length-prefixed, so no two different combinations hash the same input.
// Only the digest is kept.
func (m Material) FingerprintFor(credentialType string) string {
	if credentialType != "OAUTH2_CLIENT_CREDENTIALS" || m.Value == "" {
		return Fingerprint(m.HintSecret(credentialType))
	}
	h := sha256.New()
	for _, f := range []string{"oauth2+value", m.ClientID, m.ClientSecret, m.Value} {
		fmt.Fprintf(h, "%d:%s;", len(f), f)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Validate checks that the fields required by credentialType are present, so a
// half-supplied credential is refused at submission rather than surfacing later
// as a confusing provider 401.
func (m Material) Validate(credentialType string) error {
	switch credentialType {
	case "API_KEY", "HMAC":
		if m.Value == "" {
			return errors.New("value is required for API_KEY and HMAC credentials")
		}
	case "OAUTH2_CLIENT_CREDENTIALS":
		if m.ClientID == "" || m.ClientSecret == "" {
			return errors.New("client_id and client_secret are required for OAUTH2_CLIENT_CREDENTIALS")
		}
		if m.TokenURL == "" {
			return errors.New("token_url is required for OAUTH2_CLIENT_CREDENTIALS")
		}
		// The client secret is sent to this URL on every token request. The
		// gateway also checks it against the connector's host before each one.
		if u, err := url.Parse(m.TokenURL); err != nil || u.Scheme != "https" || u.Host == "" {
			return errors.New("token_url must be an absolute https URL: the client secret is sent to it")
		}
	case "MTLS":
		if m.ClientCert == "" || m.ClientKey == "" {
			return errors.New("client_cert and client_key are required for MTLS")
		}
	case "JWT_PASSWORD_GRANT":
		if m.Username == "" || m.Password == "" {
			return errors.New("username and password are required for JWT_PASSWORD_GRANT")
		}
		if m.LoginURL == "" {
			return errors.New("login_url is required for JWT_PASSWORD_GRANT")
		}
		// The password is posted to this URL on every token refresh.
		if u, err := url.Parse(m.LoginURL); err != nil || u.Scheme != "https" || u.Host == "" {
			return errors.New("login_url must be an absolute https URL: the password is sent to it")
		}
	case "SSH_PASSWORD":
		// SFTP login. The password goes only to the SSH server whose host key
		// the provider catalogue pins; there is no login URL.
		if m.Username == "" || m.Password == "" {
			return errors.New("username and password are required for SSH_PASSWORD")
		}
	default:
		return fmt.Errorf("unsupported credential type %q", credentialType)
	}
	return nil
}

// ToMap renders the material in the key names both backends understand. Called
// once, at write time.
func (m Material) ToMap() map[string]string {
	out := map[string]string{}
	set := func(k, v string) {
		if v != "" {
			out[k] = v
		}
	}
	set("value", m.Value)
	set("header_name", m.HeaderName)
	set("scheme", m.Scheme)
	set("client_id", m.ClientID)
	set("client_secret", m.ClientSecret)
	set("token_url", m.TokenURL)
	set("scope", m.Scope)
	set("client_cert", m.ClientCert)
	set("client_key", m.ClientKey)
	set("username", m.Username)
	set("password", m.Password)
	set("login_url", m.LoginURL)
	return out
}

// Fingerprint is the non-reversible identifier stored as metadata (§4.4). It
// lets an operator confirm which credential is installed without being able to
// reconstruct it.
func Fingerprint(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// IsPassword reports whether a credential type's secret is a person-chosen
// password (JWT_PASSWORD_GRANT, SSH_PASSWORD), which never gets a display hint.
func IsPassword(credentialType string) bool {
	return credentialType == "JWT_PASSWORD_GRANT" || credentialType == "SSH_PASSWORD"
}

// DisplayHint is the hint stored and shown for a credential. A password
// (IsPassword) gets none: unlike a provider-issued key, a password is
// chosen by a person and may be reused elsewhere, and the provider's console
// shows no suffix to match it against, so revealing part of it buys nothing.
func DisplayHint(m Material, credentialType string) string {
	if IsPassword(credentialType) {
		return ""
	}
	return HintSuffix(m.HintSecret(credentialType))
}

// HintSuffix is the last four characters, the convention provider consoles use so
// a human can match a key against the provider's own UI. Short secrets yield no
// hint rather than leaking most of themselves.
func HintSuffix(secret string) string {
	if len(secret) < 12 {
		return ""
	}
	return secret[len(secret)-4:]
}

// VaultPathFor derives where a credential is stored. Derived, never accepted from
// the caller — otherwise a tenant could point a connector at another tenant's
// path and read a credential it does not own.
func VaultPathFor(mount, tenantID, connectorID, environment string) string {
	if mount == "" {
		mount = "zoikonex"
	}
	return fmt.Sprintf("%s/tenants/%s/connectors/%s/%s",
		mount, tenantID, connectorID, strings.ToLower(environment))
}
