package invocation

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"

	"zoikonex/integration-ecosystem/internal/domain/capability"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
	"zoikonex/integration-ecosystem/internal/domain/invocation"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	"zoikonex/integration-ecosystem/internal/domain/resultcode"
)

// ResponseInterpreter reads a provider's answer when the HTTP status alone does
// not say what happened.
//
// Without one, a 2xx is success — true for most providers and false for Nexus,
// which answers a refused activation with HTTP 200 and a result code in the
// body. Recording that as SUCCESS is the most dangerous mistake this gateway can
// make, because everything downstream (billing included) trusts the ledger.
//
// Interpreters are registered per provider_name in Options.Interpreters.
type ResponseInterpreter interface {
	// PrepareBody may add per-request fields to an outbound body. Nexus uses it to
	// stamp a unique partnerTransactionId, the key its callbacks are matched on.
	// Returns the body to send and the provider transaction id it carries ("" if
	// none).
	PrepareBody(method string, body []byte) (prepared []byte, providerTransactionID string, err error)

	// Interpret classifies a response. mutates is the gateway's conservative
	// reading of whether the operation changes provider state.
	Interpret(ctx context.Context, conn *connector.Connector, op *capability.Operation, status int, body []byte, mutates bool) resultcode.Interpretation

	// Mutates says whether an operation changes provider state, from the
	// provider's own catalogue. It overrides is_retryable, which an operator
	// sets at registration: a write registered as retryable would otherwise be
	// retried and dead-lettered for replay, and against a provider that does not
	// deduplicate that is a second activation. An operation the catalogue does
	// not know must be reported as a write.
	Mutates(op *capability.Operation) bool
}

// ResponseTransactionReader is optionally implemented by a ResponseInterpreter
// whose provider issues its own transaction id in the answer (Transatel), as
// opposed to taking ours in the request (Nexus, PrepareBody). The id is
// recorded on the ledger row so the provider's later event can complete it.
type ResponseTransactionReader interface {
	ResponseTransactionID(status int, body []byte) string
}

// SentTransactionReader is a ResponseTransactionReader that also sees the body
// that was sent, for a provider whose answer may be recorded only when it
// matches what was asked: BT Wholesale echoes our order reference, and an
// answer naming another reference must not be recorded under this call. When
// an interpreter implements it, it is asked instead of ResponseTransactionID.
type SentTransactionReader interface {
	SentTransactionID(sent []byte, status int, body []byte) string
}

// ReplayReferenceReader is optionally implemented by an interpreter whose
// provider answers a successful write with an identifier the caller needs and
// cannot get back by repeating the write: BT Wholesale's site address id from
// address registration. The reference is kept in the recorded result of the
// call's idempotency key (Result.ReplayReference), so a repeat of the same
// request can be answered with it without calling the provider again.
//
// It is not a provider transaction id. It is not written to the invocation
// ledger and is never matched against provider notifications
// (CompletionMatcher), so it cannot complete or correlate anything.
type ReplayReferenceReader interface {
	ReplayReference(sent []byte, status int, body []byte) string
}

// RequestDecorator adds provider-specific headers to outbound requests, for a
// provider whose gateway requires headers that neither the adapter nor the
// capability matrix can supply.
//
// An adapter cannot add them: its headers are part of the request fingerprint
// an Idempotency-Key is checked against, so a per-request value there would
// make every retry of a key look like a different request, and a credential
// there would be in adapter code. Decorators are registered per provider_name
// in Options.Decorators; a provider without one is unaffected.
type RequestDecorator interface {
	// Prepare runs once per call, after the credential is resolved and before
	// anything is sent. It returns headers that hold for every request of the
	// call, such as a client id held in the connector's credential that only
	// some operations need. An error refuses the call with nothing sent, so a
	// missing header surfaces as configuration, not as a provider 401 or, on a
	// write, an unknown outcome. Its text is recorded: it must name what is
	// missing, never a credential value.
	Prepare(op *capability.Operation, cred *domcred.Credential) (map[string]string, error)
	// PerRequest returns headers that must differ on every HTTP request,
	// retries and the re-send after a re-login included, such as a tracking id.
	PerRequest() map[string]string
}

// ErrRequestNotPrepared: a provider's RequestDecorator refused the call before
// anything was sent, because the connection lacks configuration the operation
// needs.
var ErrRequestNotPrepared = errors.New("the request could not be prepared for this provider")

// DispatchPolicy is optionally implemented by a ResponseInterpreter. It names
// the operations that may be dispatched only by the canonical provider
// gateway (see WithCanonicalDispatch), because only that path applies the
// controls they depend on: an explicit write gate, upstream data resolution
// and a mandatory idempotency key.
//
// For such an operation the gateway refuses, before certification is
// considered and before anything is sent:
//
//   - a call not made by the canonical gateway (ErrCanonicalGatewayOnly);
//   - a call with no idempotency key store configured, or no key supplied
//     (ErrIdempotencyStoreRequired), so it can never become an untracked
//     provider write.
//
// Providers without a policy behave exactly as before.
type DispatchPolicy interface {
	CanonicalOnly(op *capability.Operation) bool
}

var (
	// ErrCanonicalGatewayOnly: the operation is reserved for the canonical
	// provider gateway and was asked for through another route.
	ErrCanonicalGatewayOnly = errors.New("this operation can only be dispatched through the canonical provider gateway, not invoked directly")
	// ErrIdempotencyStoreRequired: the operation needs a tracked idempotency
	// key, and the gateway has no key store or the call carried no key.
	ErrIdempotencyStoreRequired = errors.New("this operation requires an Idempotency-Key held by the gateway's idempotency key store, and none is configured or none was supplied")
)

// canonicalOnly reports whether op is reserved for the canonical gateway, by
// the provider's DispatchPolicy or by the connector type's. The type's
// policy (Options.CapabilityPolicies) is what keeps a connector registered
// under another provider_name from bypassing its capability's restrictions.
// A FIXED_BROADBAND connector with no type policy configured reserves every
// operation: fail closed.
func (u *usecase) canonicalOnly(conn *connector.Connector, interpreter ResponseInterpreter, op *capability.Operation) bool {
	if p, ok := interpreter.(DispatchPolicy); ok && p.CanonicalOnly(op) {
		return true
	}
	kind := strings.ToUpper(strings.TrimSpace(conn.ConnectorType))
	if p := u.opts.CapabilityPolicies[kind]; p != nil {
		return p.CanonicalOnly(op)
	}
	return kind == string(pc.CapabilityFixedBroadband)
}

// canonicalOnlyAllowed applies the dispatch policies to a call.
func (u *usecase) canonicalOnlyAllowed(ctx context.Context, conn *connector.Connector, interpreter ResponseInterpreter, op *capability.Operation, req Request) error {
	if !u.canonicalOnly(conn, interpreter, op) {
		return nil
	}
	if !isCanonicalDispatch(ctx) {
		return ErrCanonicalGatewayOnly
	}
	// Mirrors the condition under which Invoke claims the key: anything else
	// would send the request without a claim.
	if u.opts.Keys == nil || req.IdempotencyKey == "" {
		return ErrIdempotencyStoreRequired
	}
	return nil
}

// decoratorFor returns the header function for a call, or nil when the
// provider has no decorator. Auth, hop-by-hop and framing headers are dropped
// from whatever a decorator returns, as they are from a caller's.
func (u *usecase) decoratorFor(conn *connector.Connector, op *capability.Operation, cred *domcred.Credential) (func(http.Header), error) {
	d := u.opts.Decorators[strings.ToLower(strings.TrimSpace(conn.ProviderName))]
	if d == nil {
		return nil, nil
	}
	fixed, err := d.Prepare(op, cred)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRequestNotPrepared, err)
	}
	fixed = sanitizeCallerHeaders(fixed)
	return func(h http.Header) {
		for k, v := range fixed {
			h.Set(k, v)
		}
		for k, v := range sanitizeCallerHeaders(d.PerRequest()) {
			h.Set(k, v)
		}
	}, nil
}

// TokenSource issues bearer tokens for auth types that log in before calling:
// JWT_PASSWORD_GRANT (Options.Tokens) and OAUTH2_CLIENT_CREDENTIALS
// (Options.OAuth2Tokens). Implementations cache and refresh; the gateway
// only asks for a token and reports when one stopped working.
type TokenSource interface {
	Token(ctx context.Context, conn *connector.Connector, vaultPath string) (string, error)
	// Invalidate drops the cached token after the provider refused it, so the
	// next call logs in again instead of reusing a dead token until it expires.
	// rejected is the bearer token the refused call carried: only that token is
	// dropped, so a late 401 for an older token cannot evict a newer one that
	// another call has already obtained. Implementations must never log it.
	Invalidate(conn *connector.Connector, rejected string)
}

// ErrInsecureBaseURL: an OAUTH2_CLIENT_CREDENTIALS connector's base_url is not
// https, so its bearer token would travel in clear. Nothing is sent and no token
// is requested.
var ErrInsecureBaseURL = errors.New("connector base_url must be https to carry an OAuth2 bearer token (plain http only to a loopback address)")

// requireSecureBaseURL refuses a provider base_url that would carry a bearer
// token in clear: it must be https. Plain http is accepted only to a literal
// loopback address (127.0.0.0/8, ::1) — a local mock provider — which the
// production egress guard refuses to dial anyway. A host name such as
// "localhost" is not accepted, because what it resolves to is not ours to
// decide here.
func requireSecureBaseURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" {
		return ErrInsecureBaseURL
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		if ip, perr := netip.ParseAddr(u.Hostname()); perr == nil && ip.Unmap().IsLoopback() {
			return nil
		}
	}
	return ErrInsecureBaseURL
}

// The auth types that log in for a bearer token before calling.
const (
	authJWTPasswordGrant        = "JWT_PASSWORD_GRANT"
	authOAuth2ClientCredentials = "OAUTH2_CLIENT_CREDENTIALS"
)

// tokenSourceFor returns the token source for an auth type that logs in first,
// and whether the auth type is one. Each auth type has its own source: a
// JWT_PASSWORD_GRANT login and an OAuth2 token request are different exchanges
// against different credential fields. The source is nil when the auth type
// logs in but none is configured; the caller refuses the call.
func (u *usecase) tokenSourceFor(authType string) (TokenSource, bool) {
	switch authType {
	case authJWTPasswordGrant:
		return u.opts.Tokens, true
	case authOAuth2ClientCredentials:
		return u.opts.OAuth2Tokens, true
	default:
		return nil, false
	}
}

// credentialEnvProduction is the environment the gateway's credential path
// (connectors.vault_credential_path) is derived for.
const credentialEnvProduction = "PRODUCTION"

// providerReading is what an interpreter made of one attempt.
type providerReading struct {
	// interpreted is false when the attempt failed at the transport and there
	// was no answer to read; txnID is still worth recording.
	interpreted bool
	interp      resultcode.Interpretation
	txnID       string
	// replayRef is what a ReplayReferenceReader read from the answer. It is
	// kept on the Result only for a successful outcome.
	replayRef string
}

// describe renders an interpretation for the ledger's error summary.
func describe(i resultcode.Interpretation) string {
	parts := make([]string, 0, 3)
	if i.Code != "" {
		parts = append(parts, i.Code)
	}
	if i.Message != "" {
		parts = append(parts, i.Message)
	}
	s := strings.Join(parts, " ")
	if s == "" {
		s = string(i.Class)
	}
	if i.ActionToFix != "" {
		s += " — " + i.ActionToFix
	}
	return invocation.TruncateError(maskIdentifiers(s))
}

// longDigits matches runs long enough to be an MSISDN, ICCID, IMSI or IMEI.
var longDigits = regexp.MustCompile(`\d{7,}`)

// maskIdentifiers keeps the last four digits of any subscriber identifier a
// provider echoed into its message. The ledger is read by support staff, and
// MSISDN/ICCID are personal data (INT-DPR-006).
func maskIdentifiers(s string) string {
	return longDigits.ReplaceAllStringFunc(s, func(d string) string {
		return strings.Repeat("•", len(d)-4) + d[len(d)-4:]
	})
}

// MaskIdentifiers is maskIdentifiers for callers outside this package — the
// canonical provider gateway masks provider messages it returns northbound with
// exactly the rule the ledger uses, so the two cannot drift.
func MaskIdentifiers(s string) string { return maskIdentifiers(s) }

// mayHaveReachedProvider reports whether a transport failure could have
// happened after the request was delivered. Only a failure to connect proves it
// was not; a timeout or a broken read proves nothing.
func mayHaveReachedProvider(err error) bool {
	if errors.Is(err, ErrUnsupportedAuth) {
		return false
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "dial" {
		return false
	}
	return true
}

// mutates reports whether an operation may change provider state.
//
// Derived from is_retryable because that is the field the capability matrix
// already reasons about: the Nexus catalogue sets it true for reads only, and an
// operator-registered operation defaults to false. The error is deliberately in
// the safe direction — a read wrongly treated as a write reports an uncertain
// answer as OUTCOME_UNKNOWN rather than retrying it.
func mutates(op *capability.Operation) bool { return !op.IsRetryable }
