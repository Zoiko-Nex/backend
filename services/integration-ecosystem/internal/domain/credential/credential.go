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
	"errors"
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
type Credential struct {
	// Value is the API key or HMAC shared secret.
	Value string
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
}

// Resolver fetches credential material for a vault path.
type Resolver interface {
	Resolve(ctx context.Context, vaultPath string) (*Credential, error)
	// Name identifies the backend in logs and health output.
	Name() string
}
