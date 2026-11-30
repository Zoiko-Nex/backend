package providercontract

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"zoikonex/integration-ecosystem/internal/domain/resultcode"
)

// Adapter is the ED-2026-08 §6 anti-corruption layer for one provider.
//
// It is the ONLY place a provider's request shape, response shape, field names,
// content type and error vocabulary may appear. §6.1: "Provider-specific types
// never escape above the adapter boundary." Everything above receives canonical
// types; everything below is the supplier's business.
//
// Deliberately split into Build and Parse rather than a single Call: the adapter
// translates, and the existing invocation gateway performs the HTTP with the
// connector's credential, timeout, rate limit, retry policy and ledger. An
// adapter that did its own HTTP would bypass all of those, so it is structurally
// prevented from having a transport at all.
type Adapter interface {
	// Provider is the supplier this adapter speaks for, matching
	// connectors.provider_name.
	Provider() string
	// Capability is the category it serves.
	Capability() Capability
	// APIVersion is the pinned provider API version (§6.1 requires pinning).
	APIVersion() string
	// Operations lists the canonical operations supported, so the registry can
	// refuse an unsupported one before any credential is touched.
	Operations() []Operation

	// Build translates a canonical request into a provider-shaped call.
	Build(ctx context.Context, op Operation, canonical any) (*ProviderCall, error)
	// Parse translates a provider response back into the canonical response type
	// for that operation, or a canonical *Error.
	Parse(ctx context.Context, op Operation, status int, body []byte) (any, error)
}

// ConnectionBound is an adapter whose translation depends on per-connector data,
// such as registered plan, feature and status mappings (INT-ARC-012).
//
// The registry holds one adapter per (capability, provider), but mappings belong
// to one connector of one tenant. The gateway therefore binds the adapter to the
// resolved connector for every call and never uses the registered instance
// directly. ForConnector must return a fresh value: a bound adapter shared across
// calls would let one tenant's mappings answer for another's.
type ConnectionBound interface {
	ForConnector(connectorID string) Adapter
}

// InterpretedParser is an adapter whose provider answers are classified by the
// invocation gateway against the connector's result-code registry
// (ZN-INT-IDD-001 §8).
//
// The gateway hands the adapter that classification instead of letting it
// re-classify, so the ledger row and the canonical response can never disagree
// about what the provider said. An adapter implementing this must not classify
// result codes itself.
type InterpretedParser interface {
	ParseInterpreted(ctx context.Context, op Operation, interp resultcode.Interpretation, status int, body []byte) (any, error)
}

// ProviderCall is what an adapter produces: everything the gateway needs to make
// the request, and nothing about how to authenticate it. Credentials are resolved
// by the gateway from the connector's vault path, so an adapter never sees one —
// §6.1 puts supplier authentication inside the adapter boundary, but the secret
// itself stays out of adapter code, which is where it would most easily be logged.
type ProviderCall struct {
	// OperationName is the capability-matrix operation to invoke. The adapter
	// names it; the matrix decides whether it is permitted and what path it maps
	// to, so an adapter cannot reach an unregistered endpoint.
	OperationName string
	// Body is the provider-shaped payload, already encoded.
	Body []byte
	// ContentType is the encoding actually used. Not every provider takes JSON —
	// Stripe uses form encoding — so this is explicit rather than assumed.
	ContentType string
	// PathParams fill {placeholders} in the registered path template.
	PathParams map[string]string
	// Query is appended to the resolved path.
	Query map[string]string
	// Headers are provider-specific non-credential headers, e.g. an API version
	// pin. The gateway strips anything auth-related.
	Headers map[string]string
	// IdempotencyKey is forwarded to the provider where it supports one.
	IdempotencyKey string
}

// Registry resolves an adapter for a (capability, provider) pair.
//
// §6.2: the contract must let multiple providers, failover and jurisdiction
// routing be added without changing tenant-facing contracts. That is why lookup
// is by capability and provider rather than the caller naming an adapter — adding
// a second provider is a registry entry plus a routing decision, not an API change.
type Registry struct {
	mu       sync.RWMutex
	adapters map[string]Adapter // "CAPABILITY|provider" -> adapter
}

func NewRegistry() *Registry {
	return &Registry{adapters: make(map[string]Adapter)}
}

var (
	ErrNoAdapter        = fmt.Errorf("no adapter is registered for this capability and provider")
	ErrDuplicateAdapter = fmt.Errorf("an adapter is already registered for this capability and provider")
)

func key(c Capability, provider string) string {
	return string(c) + "|" + strings.ToLower(strings.TrimSpace(provider))
}

// Register adds an adapter. Duplicate registration is an error rather than a
// silent overwrite: two adapters for the same provider means one of them is dead
// code, and finding out at startup beats finding out from a mis-shaped request.
func (r *Registry) Register(a Adapter) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := key(a.Capability(), a.Provider())
	if _, exists := r.adapters[k]; exists {
		return fmt.Errorf("%w: %s", ErrDuplicateAdapter, k)
	}
	r.adapters[k] = a
	return nil
}

// Lookup finds the adapter for a capability and provider.
func (r *Registry) Lookup(c Capability, provider string) (Adapter, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	a, ok := r.adapters[key(c, provider)]
	if !ok {
		return nil, fmt.Errorf("%w: capability=%s provider=%s", ErrNoAdapter, c, provider)
	}
	return a, nil
}

// Supports reports whether an adapter handles a canonical operation.
func Supports(a Adapter, op Operation) bool {
	for _, supported := range a.Operations() {
		if supported == op {
			return true
		}
	}
	return false
}

// Providers lists the registered providers for a capability, for diagnostics and
// for the routing decision §6.2 defers until a second provider exists.
func (r *Registry) Providers(c Capability) []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	prefix := string(c) + "|"
	var out []string
	for k := range r.adapters {
		if strings.HasPrefix(k, prefix) {
			out = append(out, strings.TrimPrefix(k, prefix))
		}
	}
	return out
}
