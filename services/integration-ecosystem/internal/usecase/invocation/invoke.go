// Package invocation is the outbound gateway: the code that finally makes a
// registered connector callable.
//
// This is the piece that lets a tenant integrate once with ZoikoNex instead of
// separately with every provider. A caller names a connector and an OPERATION —
// never a URL, never a provider payload shape — and this layer resolves the
// credential, builds the request, enforces the connector's timeout and rate
// limit, retries only what is safe to retry, records the attempt in the
// invocation ledger, and hands terminal failures to the DLQ for replay.
//
// Deliberate constraints, each one load-bearing:
//
//   - Only ACTIVE connectors are callable. A DRAFT or SUSPENDED connector is
//     configuration, not capability.
//   - Only operations in the capability matrix are callable, and (when
//     REQUIRE_CONNECTOR_CERTIFICATION is on) only certified ones — v2.2 §11.
//   - Only operations flagged is_retryable are retried. Retrying a card charge
//     after an ambiguous timeout double-charges a customer.
//   - Credentials are resolved per call from the connector's vault path and never
//     returned to the caller, logged, or persisted.
package invocation

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"zoikonex/integration-ecosystem/internal/domain/capability"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	"zoikonex/integration-ecosystem/internal/domain/invocation"
	"zoikonex/integration-ecosystem/internal/domain/resultcode"
	domwh "zoikonex/integration-ecosystem/internal/domain/webhook"
	dlqUC "zoikonex/integration-ecosystem/internal/usecase/dlq"
)

var (
	ErrConnectorNotFound = errors.New("connector not found")
	ErrConnectorInactive = errors.New("connector is not ACTIVE")
	ErrOperationNotFound = errors.New("operation is not registered for this connector — register it in the capability matrix first")
	ErrNoBaseURL         = errors.New("connector has no base_url configured, so it cannot be invoked")
	ErrRateLimited       = errors.New("connector rate limit exceeded")
	ErrUnsupportedAuth   = errors.New("connector auth_type is not supported by the outbound gateway")
	// ErrIdempotencyKeyReused: the key was first used for a different request.
	ErrIdempotencyKeyReused = errors.New("this Idempotency-Key was already used for a different request")
	// ErrIdempotencyInProgress: the first request with the key has not finished.
	ErrIdempotencyInProgress = errors.New("a request with this Idempotency-Key is still in progress; query its outcome before retrying")
	// ErrIdempotencyOutcomeUnknown: the first request with the key claimed it
	// and never settled it, longer ago than any request can run, so its process
	// stopped. The call may have reached the provider. It is never sent again
	// under this key; the provider's state must be queried (INT-API-016), and
	// reconciliation reports the claim.
	ErrIdempotencyOutcomeUnknown = errors.New("the request with this Idempotency-Key was interrupted and its outcome is unknown; query the provider's state, it will not be sent again")
	// ErrProviderSuspended: the connector's circuit breaker is open or its
	// concurrency bulkhead is full. Nothing was sent, so the call may be retried
	// later, writes included.
	ErrProviderSuspended = errors.New(invocation.ProviderSuspendedMessage)
)

// maxResponseBytes caps what we read from a provider. Without it a
// misbehaving or hostile endpoint could stream until the process runs out of
// memory.
const maxResponseBytes = 2 << 20 // 2 MiB

// Request is what a caller asks for: an operation, not a URL.
type Request struct {
	ConnectorID string
	Operation   string
	// PathParams fill {placeholders} in the operation's path template.
	PathParams map[string]string
	// Query is appended to the resolved path.
	Query map[string]string
	// Body is sent verbatim for methods that carry one.
	Body []byte
	// ContentType overrides the default application/json. Needed because not every
	// provider takes JSON — Stripe uses form encoding — and only the adapter that
	// built the body knows how it was encoded.
	ContentType string
	// Headers are caller-supplied additions. Hop-by-hop and auth headers are
	// stripped — see sanitizeCallerHeaders.
	Headers map[string]string
	// IdempotencyKey is forwarded to the provider when set, and recorded on the
	// ledger row either way.
	IdempotencyKey string
}

// Result is the provider's answer, plus what we did to get it.
type Result struct {
	InvocationID string            `json:"invocation_id"`
	Status       int               `json:"status"`
	Headers      map[string]string `json:"headers,omitempty"`
	Body         []byte            `json:"-"`
	Attempts     int               `json:"attempts"`
	DurationMs   int               `json:"duration_ms"`
	Outcome      string            `json:"outcome"`
	Provider     string            `json:"provider"`
	DLQID        string            `json:"dlq_id,omitempty"`

	// What the provider said, when an interpreter could read it. Present so an
	// operator sees "GENS-0013 Invalid MSISDN — verify the MSISDN" rather than a
	// bare HTTP 200.
	ProviderCode          string   `json:"provider_code,omitempty"`
	ProviderMessage       string   `json:"provider_message,omitempty"`
	OutcomeClass          string   `json:"outcome_class,omitempty"`
	ActionToFix           string   `json:"action_to_fix,omitempty"`
	RequiresEscalation    bool     `json:"requires_escalation,omitempty"`
	WarningCodes          []string `json:"warning_codes,omitempty"`
	ProviderTransactionID string   `json:"provider_transaction_id,omitempty"`
	// ReplayReference is an identifier a successful write answered with that
	// the caller needs again on a repeat (ReplayReferenceReader). It is kept
	// in the idempotency key's recorded result, which is why it is
	// serialised, and nowhere else: not on the ledger row, not in the raw
	// invoke response, and never matched against notifications.
	ReplayReference string `json:"replay_reference,omitempty"`
	// Retryable reports whether the caller may repeat the call. Never true for a
	// write against a provider that does not deduplicate.
	Retryable bool `json:"retryable"`
	// UAT marks a call made in UAT on production.
	UAT bool `json:"uat,omitempty"`
	// Replayed marks the recorded result of an earlier request with the same
	// Idempotency-Key: nothing was sent to the provider this time.
	Replayed bool `json:"-"`
}

// Usecase is the outbound gateway port.
type Usecase interface {
	Invoke(ctx context.Context, req Request) (*Result, error)
	ListInvocations(ctx context.Context, connectorID string, limit int) ([]invocation.Record, error)
}

// Options tunes gateway behaviour from configuration.
type Options struct {
	// RequireCertification gates invocation on CERTIFIED operations (v2.2 §11).
	// Off in development so an operator can exercise a connector before the
	// sandbox signoff exists.
	RequireCertification bool
	// DefaultTimeout applies when neither operation nor connector sets one.
	DefaultTimeout time.Duration
	// MaxAttempts bounds retries regardless of the connector's retry policy, so a
	// bad policy row cannot make one call hammer a provider indefinitely.
	MaxAttempts int
	// Interpreters read provider answers that HTTP status cannot, keyed by
	// connector provider_name. A provider without one keeps 2xx-is-success.
	Interpreters map[string]ResponseInterpreter
	// Decorators add provider-specific request headers, keyed by connector
	// provider_name. A provider without one sends exactly what it did before.
	Decorators map[string]RequestDecorator
	// CapabilityPolicies reserve operations for the canonical gateway by
	// connector_type (upper case), whatever the connector's provider_name.
	// A FIXED_BROADBAND connector with no entry here has every operation
	// reserved. See DispatchPolicy.
	CapabilityPolicies map[string]DispatchPolicy
	// Tokens backs JWT_PASSWORD_GRANT. Nil leaves that auth type unsupported,
	// which fails loudly rather than calling unauthenticated.
	Tokens TokenSource
	// OAuth2Tokens backs OAUTH2_CLIENT_CREDENTIALS. Nil leaves that auth type
	// unsupported, in the same way.
	OAuth2Tokens TokenSource
	// Guardrails are the per-connector pre-dispatch checks. Nil disables them,
	// except that UAT then refuses to run at all.
	Guardrails *Guardrails
	// SIMChanges is asked before any call that changes a line's SIM (D08). Nil
	// refuses every such call: SIM-change protection fails closed.
	SIMChanges SIMChangeChecker
	// Cancellations is asked before any call that cancels a line (47 CFR
	// 64.6402(k)). Nil refuses every such call.
	Cancellations CancellationChecker
	// LineAlerts queues the customer alert sent for every SIM-change request
	// (D08, #196). Nil refuses every SIM change: an alert must go out first.
	LineAlerts SIMChangeAlerts
	// VaultMount is the mount credential paths are derived under. When set, a
	// JWT_PASSWORD_GRANT login only uses the path derived for this connector and
	// tenant, so a connector cannot be pointed at another tenant's login.
	VaultMount string
	// Completions applies provider notifications that arrived before the
	// ledger row of the call they answer. Nil leaves such a notification
	// waiting for the provider to redeliver it.
	Completions CompletionMatcher
	// Keys makes one provider call per Idempotency-Key, whatever the call's
	// outcome. Nil leaves a retried key to the HTTP idempotency layer, which
	// replays only 2xx answers.
	Keys invocation.KeyStore
	// Breakers is the per-connector circuit breaker and concurrency bulkhead
	// (INT-REL-001, INT-API-019; thresholds per ED-2026-08 §8.2, ZN-INT-IDD-001
	// §9). Keyed by connector, with a per-tenant ceiling. Nil disables both.
	//
	// State is per replica, like the local rate limiter: with N replicas the
	// effective concurrency is N × the limit. MVNOC's own limits are enforced
	// across replicas by Guardrails; this protects the provider and our workers
	// from a failing partner, not a contractual quota.
	Breakers *domwh.BreakerRegistry
}

// CompletionMatcher applies stored provider notifications to an invocation
// that has just been written (the callback receiver implements it).
type CompletionMatcher interface {
	MatchPending(ctx context.Context, tenantID, connectorID, providerTransactionID string) error
}

type usecase struct {
	connectors connector.ConnectorRepository
	operations capability.OperationRepository
	ledger     invocation.Repository
	creds      domcred.Resolver
	dlq        dlqUC.DLQUsecase
	limiter    *RateLimiter
	client     *http.Client
	logger     *slog.Logger
	opts       Options
	newID      func() string
	// oneShot sends interpreted writes that have no body, on a connection
	// used once (oneshot.go). Nil, with oneShotErr set, when client's
	// transport cannot be cloned: such writes are then refused unsent.
	oneShot    *http.Client
	oneShotErr error
}

func NewUsecase(
	connectors connector.ConnectorRepository,
	operations capability.OperationRepository,
	ledger invocation.Repository,
	creds domcred.Resolver,
	dlq dlqUC.DLQUsecase,
	limiter *RateLimiter,
	client *http.Client,
	logger *slog.Logger,
	opts Options,
	newID func() string,
) Usecase {
	if opts.DefaultTimeout <= 0 {
		opts.DefaultTimeout = 5 * time.Second
	}
	if opts.MaxAttempts <= 0 {
		opts.MaxAttempts = 3
	}
	if opts.MaxAttempts > MaxAttemptsCeiling {
		opts.MaxAttempts = MaxAttemptsCeiling
	}
	if client == nil {
		client = &http.Client{}
	}
	oneShot, oneShotErr := oneShotClient(client)
	return &usecase{
		connectors: connectors, operations: operations, ledger: ledger,
		creds: creds, dlq: dlq, limiter: limiter, client: client,
		logger: logger, opts: opts, newID: newID,
		oneShot: oneShot, oneShotErr: oneShotErr,
	}
}

func (u *usecase) ListInvocations(ctx context.Context, connectorID string, limit int) ([]invocation.Record, error) {
	return u.ledger.List(ctx, connectorID, limit)
}

// Invoke makes the call — once per Idempotency-Key. The HTTP idempotency layer
// replays only 2xx answers, so on its own a retry after OUTCOME_UNKNOWN, PENDING,
// a provider refusal or a provider 429 would be sent again: for a provider that
// does not deduplicate, a second write. The key is therefore claimed here,
// before anything is sent.
func (u *usecase) Invoke(ctx context.Context, req Request) (*Result, error) {
	if u.opts.Keys == nil || req.IdempotencyKey == "" {
		return u.invoke(ctx, req)
	}
	// Claims refer to the connector, so an unknown one is refused before the claim.
	conn, err := u.connectors.GetByID(ctx, req.ConnectorID)
	if err != nil {
		return nil, err
	}
	if conn == nil {
		return nil, ErrConnectorNotFound
	}
	fingerprint := requestFingerprint(req)
	existing, err := u.opts.Keys.Claim(ctx, conn.ConnectorID, req.IdempotencyKey, fingerprint)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return replayClaim(existing, fingerprint, time.Now())
	}

	sent := false
	res, callErr := u.invoke(withDispatchFlag(ctx, &sent), req)

	// Settle the claim even if the caller has gone away: an unsettled claim
	// answers every retry with "in progress".
	settle := context.WithoutCancel(ctx)
	if !sent || res == nil || res.InvocationID == "" {
		// Nothing reached the provider, so a retry may run afresh — after the
		// operator has, say, registered the missing test SIM.
		if rerr := u.opts.Keys.Release(settle, conn.ConnectorID, req.IdempotencyKey); rerr != nil {
			u.logger.ErrorContext(ctx, "release idempotency claim", slog.String("connector_id", conn.ConnectorID), slog.String("error", rerr.Error()))
		}
		return res, callErr
	}
	recorded := *res
	// Provider headers are not kept, like provider bodies. Result is plain data,
	// so marshalling cannot fail.
	recorded.Headers = nil
	resultJSON, _ := json.Marshal(recorded)
	errMsg := ""
	if callErr != nil {
		errMsg = callErr.Error()
	}
	if cerr := u.opts.Keys.Complete(settle, conn.ConnectorID, req.IdempotencyKey, res.InvocationID, resultJSON, errMsg); cerr != nil {
		// The claim stays in flight: retries are told to query the outcome,
		// which is the safe answer for a call that did reach the provider.
		u.logger.ErrorContext(ctx, "complete idempotency claim", slog.String("connector_id", conn.ConnectorID),
			slog.String("invocation_id", res.InvocationID), slog.String("error", cerr.Error()))
	}
	return res, callErr
}

// MaxAttemptsCeiling caps CONNECTOR_MAX_ATTEMPTS, and MaxAttemptTimeout caps
// one attempt (the connector ceiling, also applied to operations). Together
// with the 30 s backoff cap and the 60 s Nexus login limit they bound a call:
// a read at most 3 × 2 min + 2 × 30 s + 2 logins ≈ 9 min, a write (attempted
// once, renewed once on a refused token) at most 2 × (2 min + login) ≈ 6 min.
// StaleClaimAfter relies on that bound; raise neither without revisiting it.
const (
	MaxAttemptsCeiling = 3
	MaxAttemptTimeout  = 2 * time.Minute
)

// attemptTimeout is one attempt's limit: the operation's, else the
// connector's, else the default. An operation's limit is not validated where it
// is registered, so the connector ceiling is applied here: StaleClaimAfter
// depends on it.
func attemptTimeout(def time.Duration, connectorMs, operationMs int) time.Duration {
	timeout := def
	if connectorMs > 0 {
		timeout = time.Duration(connectorMs) * time.Millisecond
	}
	if operationMs > 0 {
		timeout = time.Duration(operationMs) * time.Millisecond
	}
	if timeout > MaxAttemptTimeout {
		timeout = MaxAttemptTimeout
	}
	return timeout
}

// StaleClaimAfter is how long an unsettled claim can be held by a request that
// is still running. It is well past the longest call (see MaxAttemptsCeiling),
// so an IN_FLIGHT claim older than this was left by a process that stopped
// between claiming the key and settling it.
const StaleClaimAfter = 15 * time.Minute

// replayClaim answers a request whose key another request already used.
//
// An unsettled claim is answered "in progress" while its request may still be
// running, and "outcome unknown" once it cannot be. Neither releases the claim:
// the first request may have reached the provider, and a write sent again under
// the same key could apply twice.
func replayClaim(c *invocation.KeyClaim, fingerprint string, now time.Time) (*Result, error) {
	if c.Fingerprint != fingerprint {
		return nil, ErrIdempotencyKeyReused
	}
	if c.State != invocation.KeyCompleted {
		if !c.CreatedAt.IsZero() && now.Sub(c.CreatedAt) > StaleClaimAfter {
			return nil, ErrIdempotencyOutcomeUnknown
		}
		return nil, ErrIdempotencyInProgress
	}
	var res Result
	if err := json.Unmarshal(c.ResultJSON, &res); err != nil {
		return nil, fmt.Errorf("read recorded result: %w", err)
	}
	res.Replayed = true
	if c.ErrorMessage != "" {
		return &res, errors.New(c.ErrorMessage)
	}
	return &res, nil
}

// requestFingerprint identifies what was asked, so a key reused for a different
// request is refused rather than answered with another call's result.
func requestFingerprint(req Request) string {
	asked, _ := json.Marshal(struct {
		Operation   string            `json:"operation"`
		PathParams  map[string]string `json:"path_params"`
		Query       map[string]string `json:"query"`
		Headers     map[string]string `json:"headers"`
		ContentType string            `json:"content_type"`
		Body        []byte            `json:"body"`
	}{req.Operation, req.PathParams, req.Query, req.Headers, req.ContentType, req.Body})
	sum := sha256.Sum256(asked)
	return hex.EncodeToString(sum[:])
}

func (u *usecase) invoke(ctx context.Context, req Request) (*Result, error) {
	started := time.Now()

	// ── Resolve what we are allowed to call ──────────────────────────────────
	// Both lookups are tenant-scoped in the repository layer, so a caller cannot
	// invoke another tenant's connector by guessing its id.
	conn, err := u.connectors.GetByID(ctx, req.ConnectorID)
	if err != nil {
		return nil, err
	}
	if conn == nil {
		return nil, ErrConnectorNotFound
	}
	interpreter := u.opts.Interpreters[strings.ToLower(strings.TrimSpace(conn.ProviderName))]

	// ACTIVE serves everyone. A SANDBOX connector whose provider has no sandbox
	// (uat_mode PRODUCTION_TEST_SUBSCRIBERS — MVNOC Nexus) is in UAT on
	// production: it runs, but only against registered test subscribers, and
	// every call is flagged UAT on the ledger. Anything else is refused.
	uat := false
	switch {
	case conn.Status == connector.StatusActive:
	case conn.Status == connector.StatusSandbox && conn.UATMode == guardrail.UATProductionTestSubscribers && interpreter != nil:
		uat = true
	default:
		return u.reject(ctx, conn, req, "", started, fmt.Errorf("%w (status %s)", ErrConnectorInactive, conn.Status))
	}
	ctx = withUAT(ctx, uat)
	if strings.TrimSpace(conn.BaseURL) == "" {
		return u.reject(ctx, conn, req, "", started, ErrNoBaseURL)
	}

	op, err := u.operations.GetByName(ctx, req.ConnectorID, req.Operation)
	if err != nil {
		return nil, err
	}
	if op == nil {
		return u.reject(ctx, conn, req, "", started, ErrOperationNotFound)
	}
	// Before certification, so neither certifying the operation nor turning
	// REQUIRE_CONNECTOR_CERTIFICATION off opens it to a direct call.
	if err := u.canonicalOnlyAllowed(ctx, conn, interpreter, op, req); err != nil {
		return u.reject(ctx, conn, req, op.HTTPMethod, started, err)
	}
	// Certification is what UAT exists to produce, so it is not required during
	// UAT — but a REVOKED operation is refused in every state.
	if err := op.IsInvocable(u.opts.RequireCertification && !uat); err != nil {
		return u.reject(ctx, conn, req, op.HTTPMethod, started, err)
	}

	writes := mutates(op)
	if interpreter != nil {
		writes = interpreter.Mutates(op)
	}

	targetURL, err := u.buildURL(conn, op, req)
	if err != nil {
		return u.reject(ctx, conn, req, op.HTTPMethod, started, err)
	}

	// ── Rate limit before spending a credential lookup or a socket ───────────
	if !u.limiter.Allow(conn.ConnectorID, conn.RateLimitPerMinute) {
		res := u.record(ctx, conn, op, req, targetURL, started, 0, 0, 0, 1, invocation.OutcomeRateLimited,
			fmt.Sprintf("local limiter refused: %d/min", conn.RateLimitPerMinute), "", nil)
		return res, ErrRateLimited
	}

	// ── Guardrails: UAT confinement and brand authorization ──────────────────
	// The provider's rate budget is taken later, per attempt, immediately before
	// each request leaves.
	if uat {
		if scope, ok := interpreter.(UATScope); ok && scope.UATUnverifiable(op) {
			return u.reject(ctx, conn, req, op.HTTPMethod, started, ErrUATUnverifiableOperation)
		}
	}
	var inspector RequestInspector
	if ri, ok := interpreter.(RequestInspector); ok {
		inspector = ri
	}
	catalogueWrite := false
	if cs, ok := interpreter.(UATCatalogueScope); ok {
		catalogueWrite = cs.UATCatalogueWrite(op)
	}
	callTarget, err := u.opts.Guardrails.check(ctx, conn, inspector, req, writes, uat, catalogueWrite)
	if err != nil {
		return u.reject(ctx, conn, req, op.HTTPMethod, started, err)
	}
	checks, err := u.checkLines(ctx, conn, interpreter, inspector, op, req)
	if err != nil {
		return u.reject(ctx, conn, req, op.HTTPMethod, started, err)
	}

	cred, err := u.creds.Resolve(ctx, conn.VaultCredentialPath)
	if err != nil {
		// Fail closed. An unauthenticated call would come back as a confusing
		// provider 401 and look like the provider's fault.
		return u.reject(ctx, conn, req, op.HTTPMethod, started,
			fmt.Errorf("credential resolution failed for %s: %w", conn.ProviderName, err))
	}
	decorate, err := u.decoratorFor(conn, op, cred)
	if err != nil {
		return u.reject(ctx, conn, req, op.HTTPMethod, started, err)
	}

	timeout := attemptTimeout(u.opts.DefaultTimeout, conn.TimeoutMs, op.TimeoutMs)

	// Go's HTTP client resends a request it considers idempotent when a reused
	// keep-alive connection fails before the answer, and an Idempotency-Key
	// header makes a POST qualify. Nexus, BT Wholesale and Transatel are not
	// known to deduplicate a write, so their writes must reach the provider
	// at most once per attempt. Providers with no interpreter (Stripe) keep
	// the client's behaviour.
	noTransportResend := writes && interpreter != nil
	if noTransportResend && !carriesBody(op, req.Body) && u.oneShot == nil {
		return u.reject(ctx, conn, req, op.HTTPMethod, started,
			fmt.Errorf("%w: a write with no body is sent on a connection used once, and none is available: %w", ErrRequestNotPrepared, u.oneShotErr))
	}

	// A write is attempted once and never dead-lettered for replay, whatever
	// is_retryable says (INT-API-015).
	replayable := op.IsRetryable && !writes

	maxAttempts := 1
	if replayable {
		maxAttempts = u.retryAttempts(conn)
	}

	// Auth types that log in first get their bearer token here, once per call.
	var bearer string
	tokens, logsIn := u.tokenSourceFor(conn.AuthType)
	// An OAuth2 bearer token is never sent in clear. Checked before the token is
	// requested, so an insecure connector costs no token either.
	if conn.AuthType == authOAuth2ClientCredentials {
		if err := requireSecureBaseURL(conn.BaseURL); err != nil {
			return u.reject(ctx, conn, req, op.HTTPMethod, started, err)
		}
	}
	if logsIn {
		// The login sends a stored secret to a stored URL, so it only uses the
		// path derived for this connector and tenant: a connector cannot be
		// pointed at another tenant's credential.
		if u.opts.VaultMount != "" {
			want := domcred.VaultPathFor(u.opts.VaultMount, conn.TenantID, conn.ConnectorID, credentialEnvProduction)
			if conn.VaultCredentialPath != want {
				return u.reject(ctx, conn, req, op.HTTPMethod, started,
					fmt.Errorf("credential path is not the one derived for this connector; submit the credential through onboarding"))
			}
		}
		if tokens == nil {
			return u.reject(ctx, conn, req, op.HTTPMethod, started,
				fmt.Errorf("%w: %s requires a token source, and none is configured", ErrUnsupportedAuth, conn.AuthType))
		}
		if bearer, err = tokens.Token(ctx, conn, conn.VaultCredentialPath); err != nil {
			return u.reject(ctx, conn, req, op.HTTPMethod, started,
				fmt.Errorf(invocation.LoginFailedFormat, conn.ProviderName, err))
		}
	}

	var (
		lastStatus      int
		lastBody        []byte
		lastHeaders     map[string]string
		lastErr         error
		lastSentBytes   = len(req.Body)
		lastReading     *providerReading
		attemptsMade    int
		reauthenticated bool
	)

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		attemptsMade = attempt

		// Each attempt is a new request to the provider and carries its own
		// transaction id. Nexus confirmed (2026-10-21) the id is for tracing, not
		// deduplication, so reusing one across attempts would only make two calls
		// indistinguishable in its logs and in callbacks.
		send := req
		var txnID string
		if interpreter != nil && len(req.Body) > 0 && op.HTTPMethod != http.MethodGet {
			prepared, id, perr := interpreter.PrepareBody(op.HTTPMethod, req.Body)
			if perr != nil {
				return u.reject(ctx, conn, req, op.HTTPMethod, started, fmt.Errorf("prepare request: %w", perr))
			}
			send.Body, txnID = prepared, id
		}

		// A SIM change or cancellation is rechecked right before it is sent: the
		// lock may have been turned on during login (D08 A4). A write has one attempt.
		if cerr := checks.confirm(ctx, conn); cerr != nil {
			return u.reject(ctx, conn, req, op.HTTPMethod, started, cerr)
		}

		// Every attempt that will reach the provider counts against its limits.
		if rerr := u.opts.Guardrails.reserve(ctx, conn, op, inspector, callTarget, writes); rerr != nil {
			var refusal *guardrail.Refusal
			if attempt == 1 && errors.As(rerr, &refusal) {
				res := u.record(ctx, conn, op, req, targetURL, started, 0, 0, 0, 1, invocation.OutcomeRateLimited,
					invocation.TruncateError(refusal.Error()), "", nil)
				return res, fmt.Errorf("%w: %w", ErrRateLimited, refusal)
			}
			if attempt == 1 {
				return u.reject(ctx, conn, req, op.HTTPMethod, started, rerr)
			}
			// A later retry is not sent; the previous attempt's answer stands.
			attemptsMade = attempt - 1
			break
		}

		// A caller already gone before anything is sent gets nothing sent. Checked
		// before admission so a refusal here never holds a breaker slot.
		if writes {
			if cerr := ctx.Err(); cerr != nil {
				return u.reject(ctx, conn, req, op.HTTPMethod, started,
					fmt.Errorf("caller cancelled before dispatch; nothing was sent: %w", cerr))
			}
		}

		// Admitted after the rate reservation, so a refused attempt never feeds
		// the breaker a fake observation (a released slot must carry a real
		// outcome). The reserved budget is spent unused — the safe direction.
		if u.opts.Breakers != nil {
			state, admitted := u.opts.Breakers.Admit(conn.ConnectorID, conn.TenantID)
			if !admitted {
				if attempt == 1 {
					return u.reject(ctx, conn, req, op.HTTPMethod, started,
						fmt.Errorf(invocation.ProviderSuspendedFormat, ErrProviderSuspended, state))
				}
				// A later retry is not sent; the previous attempt's answer stands.
				attemptsMade = attempt - 1
				break
			}
		}

		// From here a write runs to its own answer. Cancelling it cannot undo it
		// at the provider; it can only turn a known outcome into OUTCOME_UNKNOWN
		// (INT-API-016) — a client disconnecting, or a deploy cutting the HTTP
		// drain short. The connector timeout still bounds it. A read stays
		// cancellable: abandoning it changes nothing.
		if writes {
			ctx = context.WithoutCancel(ctx)
		}

		markDispatched(ctx)
		status, body, headers, err := u.doAttempt(ctx, conn, op, send, targetURL, cred, bearer, timeout, decorate, noTransportResend)

		// A refused bearer token is renewed once. The provider rejected the call
		// before acting on it, so repeating it is safe even for a write — unlike
		// every other failure on a write.
		if err == nil && status == http.StatusUnauthorized && bearer != "" && !reauthenticated {
			reauthenticated = true
			tokens.Invalidate(conn, bearer)
			fresh, terr := tokens.Token(ctx, conn, conn.VaultCredentialPath)
			if terr != nil {
				// The original 401 stands and is what gets recorded; the reason the
				// re-login failed is only here.
				u.logger.WarnContext(ctx, "re-login after 401 failed",
					slog.String("connector_id", conn.ConnectorID), slog.String("tenant_id", conn.TenantID),
					slog.String("correlation_id", correlationFrom(ctx)), slog.String("error", terr.Error()))
			} else if cerr := checks.confirm(ctx, conn); cerr != nil {
				// The re-login took time too; a lock turned on meanwhile stops
				// the resend, and the 401 (nothing done) stands.
				u.logger.WarnContext(ctx, "re-send after re-login refused by the line lock recheck",
					slog.String("connector_id", conn.ConnectorID), slog.String("error", cerr.Error()))
			} else if rerr := u.opts.Guardrails.reserve(ctx, conn, op, inspector, callTarget, writes); rerr != nil {
				// The resend is a provider call like any other; out of budget, the
				// 401 stands.
				u.logger.WarnContext(ctx, "re-send after re-login refused by rate policy",
					slog.String("connector_id", conn.ConnectorID), slog.String("error", rerr.Error()))
			} else {
				bearer = fresh
				status, body, headers, err = u.doAttempt(ctx, conn, op, send, targetURL, cred, bearer, timeout, decorate, noTransportResend)
			}
		}
		lastStatus, lastBody, lastHeaders, lastErr = status, body, headers, err
		lastSentBytes = len(send.Body)

		var reading *providerReading
		if interpreter != nil && err == nil {
			if txnID == "" {
				if r, ok := interpreter.(SentTransactionReader); ok {
					txnID = r.SentTransactionID(send.Body, status, body)
				} else if r, ok := interpreter.(ResponseTransactionReader); ok {
					txnID = r.ResponseTransactionID(status, body)
				}
			}
			replayRef := ""
			if r, ok := interpreter.(ReplayReferenceReader); ok {
				replayRef = r.ReplayReference(send.Body, status, body)
			}
			reading = &providerReading{
				interpreted: true,
				interp:      interpreter.Interpret(ctx, conn, op, status, body, writes),
				txnID:       txnID,
				replayRef:   replayRef,
			}
		}
		if u.opts.Breakers != nil {
			u.opts.Breakers.Release(conn.ConnectorID, conn.TenantID, providerHealthy(status, err, reading))
		}

		if reading != nil {
			lastReading = reading
			if reading.interp.Outcome == invocation.OutcomeSuccess || reading.interp.Outcome == invocation.OutcomePending {
				res := u.record(ctx, conn, op, req, targetURL, started, status, len(send.Body), len(body),
					attempt, reading.interp.Outcome, "", "", reading)
				res.Body = body
				res.Headers = headers
				return res, nil
			}
			if attempt == maxAttempts || !reading.interp.Retryable {
				break
			}
		} else {
			if interpreter != nil {
				lastReading = &providerReading{txnID: txnID}
			}
			if err == nil && status >= 200 && status < 300 {
				res := u.record(ctx, conn, op, req, targetURL, started, status, len(send.Body), len(body),
					attempt, invocation.OutcomeSuccess, "", "", nil)
				res.Body = body
				res.Headers = headers
				return res, nil
			}
			if attempt == maxAttempts || !u.shouldRetry(status, err) {
				break
			}
		}

		// Back off, but never past the caller's deadline.
		delay := u.backoff(conn, attempt)
		select {
		case <-ctx.Done():
			lastErr = ctx.Err()
			goto finished
		case <-time.After(delay):
		}
	}

finished:
	outcome, summary := classify(lastStatus, lastErr, lastBody)
	switch {
	case lastReading != nil && lastReading.interpreted:
		outcome, summary = lastReading.interp.Outcome, describe(lastReading.interp)
	case interpreter != nil && lastErr != nil && writes && mayHaveReachedProvider(lastErr):
		// The connection failed after the request may have been delivered. A
		// provider that answers business outcomes in the body gives no other
		// signal, so the effect of this write is unknown and must be established
		// by a status query, never by a retry (INT-API-016).
		outcome = invocation.OutcomeOutcomeUnknown
		summary = invocation.TruncateError("the request may have reached " + conn.ProviderName +
			" before the connection failed; query provider state before retrying: " + summary)
	}

	// Terminal failure on a retryable operation is exactly what the DLQ is for:
	// the work is not lost, and an operator can replay it once the provider is
	// healthy. A non-retryable operation is not enqueued — replaying it is the
	// double-charge we are trying to avoid.
	dlqID := ""
	if replayable {
		dlqID = u.enqueueDLQ(ctx, conn, op, req, summary)
	}

	res := u.record(ctx, conn, op, req, targetURL, started, lastStatus, lastSentBytes, len(lastBody),
		attemptsMade, outcome, summary, dlqID, lastReading)
	res.Body = lastBody
	res.Headers = lastHeaders
	if lastErr != nil {
		return res, fmt.Errorf("%s %s failed after %d attempt(s): %w", conn.ProviderName, req.Operation, attemptsMade, lastErr)
	}
	// A provider error is not a gateway error: the caller gets the status and body
	// and decides. Returning an error here would hide a meaningful 402/409 behind
	// a generic failure.
	return res, nil
}

// doAttempt performs one HTTP round trip.
func (u *usecase) doAttempt(
	ctx context.Context,
	conn *connector.Connector,
	op *capability.Operation,
	req Request,
	targetURL string,
	cred *domcred.Credential,
	bearer string,
	timeout time.Duration,
	decorate func(http.Header),
	noTransportResend bool,
) (int, []byte, map[string]string, error) {
	attemptCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var bodyReader io.Reader
	if carriesBody(op, req.Body) {
		bodyReader = bytes.NewReader(req.Body)
	}

	httpReq, err := http.NewRequestWithContext(attemptCtx, op.HTTPMethod, targetURL, bodyReader)
	if err != nil {
		return 0, nil, nil, err
	}
	if noTransportResend && bodyReader != nil {
		// Without GetBody the client cannot rewind the body, so it never sends
		// this write a second time; the Idempotency-Key header is still sent.
		// A write with no body is sent on a connection used once instead.
		httpReq.GetBody = nil
	}

	httpReq.Header.Set("Accept", "application/json")
	if len(req.Body) > 0 {
		contentType := req.ContentType
		if contentType == "" {
			contentType = "application/json"
		}
		httpReq.Header.Set("Content-Type", contentType)
	}
	for k, v := range op.StaticHeaders {
		httpReq.Header.Set(k, v)
	}
	for k, v := range sanitizeCallerHeaders(req.Headers) {
		httpReq.Header.Set(k, v)
	}
	if req.IdempotencyKey != "" {
		httpReq.Header.Set("Idempotency-Key", req.IdempotencyKey)
	}
	// Correlation propagates outward so a provider's support team can be given
	// the same id that appears in our ledger.
	if corr := correlationFrom(ctx); corr != "" {
		httpReq.Header.Set("X-Correlation-ID", corr)
	}

	// Provider-required headers go after the caller's, so a caller cannot
	// override them, and before auth, which always has the last word.
	if decorate != nil {
		decorate(httpReq.Header)
	}

	if err := applyAuth(httpReq, conn, cred, bearer, req.Body); err != nil {
		return 0, nil, nil, err
	}

	client := u.client
	if noTransportResend && bodyReader == nil {
		// Nothing to withhold from the client's resend: the connection is
		// never reused instead, and a redirect is never followed.
		if u.oneShot == nil {
			return 0, nil, nil, fmt.Errorf("%w: no connection-per-write client: %w", ErrRequestNotPrepared, u.oneShotErr)
		}
		client = u.oneShot
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return 0, nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if readErr != nil {
		return resp.StatusCode, body, nil, readErr
	}

	// Only a conservative allow-list is passed back: provider Set-Cookie or
	// auth-adjacent headers must not leak into our own response.
	headers := map[string]string{}
	for _, h := range []string{"Content-Type", "X-Request-Id", "X-Correlation-ID", "Retry-After", "RateLimit-Remaining"} {
		if v := resp.Header.Get(h); v != "" {
			headers[h] = v
		}
	}
	return resp.StatusCode, body, headers, nil
}

// carriesBody reports whether a request is sent with a body.
func carriesBody(op *capability.Operation, body []byte) bool {
	return len(body) > 0 && op.HTTPMethod != http.MethodGet
}

// applyAuth attaches connector credentials to the outbound request.
func applyAuth(httpReq *http.Request, conn *connector.Connector, cred *domcred.Credential, bearer string, body []byte) error {
	switch conn.AuthType {
	case authJWTPasswordGrant, authOAuth2ClientCredentials:
		// The login happened before the attempt loop; the password or client
		// secret itself never travels on a business call.
		if bearer == "" {
			return fmt.Errorf("%s connector %s has no bearer token", conn.AuthType, conn.ConnectorID)
		}
		httpReq.Header.Set("Authorization", "Bearer "+bearer)
		return nil

	case "API_KEY":
		if cred.Value == "" {
			return fmt.Errorf("API_KEY connector %s resolved an empty credential", conn.ConnectorID)
		}
		header := cred.HeaderName
		if header == "" {
			header = "Authorization"
		}
		value := cred.Value
		if cred.Scheme != "" {
			value = cred.Scheme + " " + value
		} else if strings.EqualFold(header, "Authorization") {
			// A bare key in an Authorization header is rejected by most providers.
			value = "Bearer " + value
		}
		httpReq.Header.Set(header, value)
		return nil

	case "HMAC":
		if cred.Value == "" {
			return fmt.Errorf("HMAC connector %s resolved an empty signing secret", conn.ConnectorID)
		}
		// Same construction as our outbound webhooks: timestamp inside the signed
		// material so a captured request cannot be replayed indefinitely.
		ts := fmt.Sprintf("%d", time.Now().UTC().Unix())
		mac := hmac.New(sha256.New, []byte(cred.Value))
		mac.Write([]byte(ts))
		mac.Write([]byte("."))
		mac.Write(body)
		httpReq.Header.Set("X-ZoikoNex-Timestamp", ts)
		httpReq.Header.Set("X-ZoikoNex-Signature", "t="+ts+",v1="+hex.EncodeToString(mac.Sum(nil)))
		return nil

	case "MTLS":
		// Needs a per-connector TLS client certificate, which means a per-connector
		// http.Client rather than the shared one.
		return fmt.Errorf("%w: MTLS requires a per-connector TLS client (not yet wired)", ErrUnsupportedAuth)

	default:
		return fmt.Errorf("%w: %s", ErrUnsupportedAuth, conn.AuthType)
	}
}

// buildURL joins the connector base URL with the operation's resolved path.
func (u *usecase) buildURL(conn *connector.Connector, op *capability.Operation, req Request) (string, error) {
	path, err := op.ResolvePath(req.PathParams)
	if err != nil {
		return "", err
	}

	base, err := url.Parse(strings.TrimRight(conn.BaseURL, "/"))
	if err != nil {
		return "", fmt.Errorf("connector base_url is not a valid URL: %w", err)
	}
	if base.Host == "" {
		return "", ErrNoBaseURL
	}
	if base.Scheme != "https" && base.Scheme != "http" {
		return "", fmt.Errorf("connector base_url scheme %q is not allowed", base.Scheme)
	}

	target := *base
	target.Path = base.Path + path

	if len(req.Query) > 0 {
		q := target.Query()
		for k, v := range req.Query {
			q.Set(k, v)
		}
		target.RawQuery = q.Encode()
	}

	// Final assertion: the resolved target must still be the registered host. If
	// path resolution ever produced something host-changing, this catches it
	// before a credential is attached.
	if target.Host != base.Host {
		return "", fmt.Errorf("resolved target host %q does not match the connector host %q", target.Host, base.Host)
	}
	return target.String(), nil
}

// sanitizeCallerHeaders drops anything a caller must not be able to set: auth
// (would override the resolved credential), hop-by-hop headers, and framing
// headers that would corrupt the request.
func sanitizeCallerHeaders(in map[string]string) map[string]string {
	blocked := map[string]bool{
		"authorization": true, "proxy-authorization": true, "cookie": true,
		"host": true, "content-length": true, "connection": true,
		"transfer-encoding": true, "upgrade": true, "te": true, "trailer": true,
		"keep-alive": true, "proxy-connection": true,
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		lk := strings.ToLower(strings.TrimSpace(k))
		if blocked[lk] || strings.HasPrefix(lk, "x-zoikonex-") {
			continue
		}
		// Header injection guard: a newline in a value can inject a second header.
		if strings.ContainsAny(v, "\r\n") {
			continue
		}
		out[k] = v
	}
	return out
}

// providerHealthy says whether one attempt is evidence the provider is
// working, for the circuit breaker. It measures the provider, not the request:
// a refused activation, a validation error or a missing subscriber is a healthy
// provider giving a correct answer, and counting it would let one bad caller
// suspend a partner for every tenant. Failures are the transient classes of
// ED-2026-08 §8.3 — transport errors, timeouts, 408/425/429 and 5xx — plus an
// interpreted answer that says the provider (or the carrier behind it) is
// failing or throttling.
func providerHealthy(status int, err error, r *providerReading) bool {
	if err != nil {
		// The caller giving up, or a configuration error before sending, says
		// nothing about the provider.
		return errors.Is(err, context.Canceled) || errors.Is(err, ErrUnsupportedAuth)
	}
	switch {
	case status >= 500, status == http.StatusRequestTimeout, status == http.StatusTooEarly,
		status == http.StatusTooManyRequests:
		return false
	}
	if r != nil && r.interpreted {
		switch r.interp.Class {
		case resultcode.ClassTransient, resultcode.ClassProviderFault, resultcode.ClassRateLimited:
			return false
		}
	}
	return true
}

// shouldRetry decides whether another attempt is worth making.
func (u *usecase) shouldRetry(status int, err error) bool {
	if err != nil {
		// A deadline the caller cancelled is not retryable — the caller is gone.
		if errors.Is(err, context.Canceled) {
			return false
		}
		return true
	}
	switch {
	case status == 408 || status == 425 || status == 429:
		return true
	case status >= 500:
		return true
	default:
		// Every other 4xx is a request the provider understood and refused.
		// Retrying an identical request produces an identical refusal.
		return false
	}
}

func (u *usecase) retryAttempts(conn *connector.Connector) int {
	attempts := 1
	if conn.RetryPolicy != nil && conn.RetryPolicy.MaxAttempts > 0 {
		attempts = conn.RetryPolicy.MaxAttempts
	}
	if attempts > u.opts.MaxAttempts {
		attempts = u.opts.MaxAttempts
	}
	if attempts < 1 {
		attempts = 1
	}
	return attempts
}

func (u *usecase) backoff(conn *connector.Connector, attempt int) time.Duration {
	base := 200 * time.Millisecond
	if conn.RetryPolicy != nil && conn.RetryPolicy.BackoffSeconds > 0 {
		base = time.Duration(conn.RetryPolicy.BackoffSeconds) * time.Second
	}
	if conn.RetryPolicy != nil && strings.EqualFold(conn.RetryPolicy.BackoffType, "EXPONENTIAL") {
		d := base
		for i := 1; i < attempt; i++ {
			d *= 2
			if d > 30*time.Second {
				return 30 * time.Second
			}
		}
		return d
	}
	return base
}

// classify turns a transport error or HTTP status into a ledger outcome.
func classify(status int, err error, body []byte) (string, string) {
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return invocation.OutcomeTimeout, "provider did not respond before the connector timeout"
		}
		if errors.Is(err, context.Canceled) {
			return invocation.OutcomeTransportError, "call cancelled by the caller"
		}
		if errors.Is(err, ErrUnsupportedAuth) {
			return invocation.OutcomeRejected, invocation.TruncateError(err.Error())
		}
		return invocation.OutcomeTransportError, invocation.TruncateError(err.Error())
	}
	if status >= 200 && status < 300 {
		return invocation.OutcomeSuccess, ""
	}
	summary := fmt.Sprintf("provider returned %d", status)
	if len(body) > 0 {
		summary += ": " + strings.TrimSpace(string(body))
	}
	return invocation.OutcomeProviderError, invocation.TruncateError(summary)
}

// reject records a call refused before it left the process.
func (u *usecase) reject(ctx context.Context, conn *connector.Connector, req Request, method string, started time.Time, cause error) (*Result, error) {
	if method == "" {
		method = "-"
	}
	res := &Result{
		InvocationID: u.newID(),
		Attempts:     0,
		DurationMs:   int(time.Since(started).Milliseconds()),
		Outcome:      invocation.OutcomeRejected,
		Provider:     conn.ProviderName,
	}
	rec := &invocation.Record{
		InvocationID: res.InvocationID, ConnectorID: conn.ConnectorID, TenantID: conn.TenantID,
		BrandID: conn.BrandID, DataResidencyRegion: conn.DataResidencyRegion,
		OperationName: req.Operation, ProviderName: conn.ProviderName, HTTPMethod: method,
		RequestURL: redactBaseURL(conn.BaseURL), RequestBytes: len(req.Body),
		Attempts: 0, DurationMs: res.DurationMs, Outcome: invocation.OutcomeRejected,
		ErrorSummary:   invocation.TruncateError(cause.Error()),
		IdempotencyKey: req.IdempotencyKey, CorrelationID: correlationFrom(ctx),
		CreatedAt: time.Now().UTC(), IsUAT: isUAT(ctx),
	}
	// Written whatever happened to the caller: a ledger row lost to a cancelled
	// context is lost exactly when the provider may have acted.
	ctx = context.WithoutCancel(ctx)
	if err := u.ledger.Create(ctx, rec); err != nil {
		u.logger.ErrorContext(ctx, "failed to write invocation ledger row", slog.String("error", err.Error()))
	}
	return res, cause
}

// record writes the ledger row for a completed attempt sequence.
func (u *usecase) record(
	ctx context.Context,
	conn *connector.Connector,
	op *capability.Operation,
	req Request,
	targetURL string,
	started time.Time,
	status, reqBytes, respBytes, attempts int,
	outcome, summary, dlqID string,
	reading *providerReading,
) *Result {
	res := &Result{
		InvocationID: u.newID(),
		Status:       status,
		Attempts:     attempts,
		DurationMs:   int(time.Since(started).Milliseconds()),
		Outcome:      outcome,
		Provider:     conn.ProviderName,
		DLQID:        dlqID,
		UAT:          isUAT(ctx),
	}
	if reading != nil {
		res.ProviderTransactionID = reading.txnID
		if reading.interpreted && outcome == invocation.OutcomeSuccess {
			// Only a successful answer's reference may answer a repeat. It is
			// not copied to the ledger row below.
			res.ReplayReference = reading.replayRef
		}
		if reading.interpreted {
			res.ProviderCode = reading.interp.Code
			res.ProviderMessage = reading.interp.Message
			res.OutcomeClass = string(reading.interp.Class)
			res.ActionToFix = reading.interp.ActionToFix
			res.RequiresEscalation = reading.interp.RequiresEscalation
			res.WarningCodes = reading.interp.WarningCodes
			res.Retryable = reading.interp.Retryable
		}
	}
	rec := &invocation.Record{
		InvocationID: res.InvocationID, ConnectorID: conn.ConnectorID, TenantID: conn.TenantID,
		BrandID: conn.BrandID, DataResidencyRegion: conn.DataResidencyRegion,
		OperationName: op.OperationName, ProviderName: conn.ProviderName, HTTPMethod: op.HTTPMethod,
		RequestURL: redactURL(targetURL), RequestBytes: reqBytes,
		ResponseStatus: status, ResponseBytes: respBytes,
		Attempts: attempts, DurationMs: res.DurationMs,
		Outcome: outcome, ErrorSummary: summary, DLQID: dlqID,
		IdempotencyKey: req.IdempotencyKey, CorrelationID: correlationFrom(ctx),
		CreatedAt: time.Now().UTC(),

		ProviderResultCode: res.ProviderCode, ProviderResultClass: res.OutcomeClass,
		ProviderWarningCodes: res.WarningCodes, ProviderTransactionID: res.ProviderTransactionID,
		IsUAT: res.UAT,
	}
	// Written whatever happened to the caller: a ledger row lost to a cancelled
	// context is lost exactly when the provider may have acted.
	ctx = context.WithoutCancel(ctx)
	if err := u.ledger.Create(ctx, rec); err != nil {
		u.logger.ErrorContext(ctx, "failed to write invocation ledger row", slog.String("error", err.Error()))
		return res
	}
	if u.opts.Completions != nil && rec.ProviderTransactionID != "" {
		if err := u.opts.Completions.MatchPending(ctx, rec.TenantID, rec.ConnectorID, rec.ProviderTransactionID); err != nil {
			// The notification stays UNMATCHED and is applied on redelivery.
			u.logger.ErrorContext(ctx, "could not apply notifications waiting for this invocation",
				slog.String("invocation_id", rec.InvocationID), slog.String("error", err.Error()))
		}
	}
	return res
}

// enqueueDLQ hands a terminal failure to the dead-letter queue. Returns "" if
// enqueueing itself failed — the invocation record still captures the failure, so
// the event is never invisible even in that case.
func (u *usecase) enqueueDLQ(ctx context.Context, conn *connector.Connector, op *capability.Operation, req Request, reason string) string {
	id := u.newID()
	payload := fmt.Sprintf(
		`{"connector_id":%q,"operation":%q,"path_params":%s,"idempotency_key":%q}`,
		conn.ConnectorID, op.OperationName, jsonMap(maskedParams(req.PathParams)), req.IdempotencyKey,
	)
	err := u.dlq.EnqueueRecord(ctx, dlqUC.EnqueueRequest{
		DLQID:               id,
		ConnectorID:         conn.ConnectorID,
		TenantID:            conn.TenantID,
		DataResidencyRegion: conn.DataResidencyRegion,
		EventType:           "ConnectorInvocationFailed",
		PayloadJSON:         payload,
		FailureReason:       reason,
	})
	if err != nil {
		u.logger.ErrorContext(ctx, "failed to enqueue DLQ record for failed invocation",
			slog.String("connector_id", conn.ConnectorID),
			slog.String("operation", op.OperationName),
			slog.String("error", err.Error()))
		return ""
	}
	return id
}

// maskedParams masks subscriber identifiers in path parameter values before
// they are stored (a DLQ payload is read by support staff, INT-DPR-006).
func maskedParams(params map[string]string) map[string]string {
	if len(params) == 0 {
		return params
	}
	out := make(map[string]string, len(params))
	for k, v := range params {
		out[k] = maskIdentifiers(v)
	}
	return out
}

// redactURL strips query values before persisting a URL: providers routinely
// accept api_key or token as a query parameter.
func redactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	if u.RawQuery != "" {
		q := u.Query()
		for k := range q {
			q.Set(k, "REDACTED")
		}
		u.RawQuery = q.Encode()
	}
	u.User = nil
	// A provider that addresses lines in the path (Transatel's
	// /sim-serial/{iccid}) would otherwise put a full ICCID or MSISDN in the
	// ledger. Masked the way provider messages are.
	path := u.EscapedPath()
	u.Path, u.RawPath = "", ""
	out := u.String()
	if i := strings.Index(out, "?"); i >= 0 {
		return out[:i] + maskIdentifiers(path) + out[i:]
	}
	return out + maskIdentifiers(path)
}

func redactBaseURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return raw
	}
	u.User = nil
	u.RawQuery = ""
	return u.String()
}

func jsonMap(m map[string]string) string {
	if len(m) == 0 {
		return "{}"
	}
	var b strings.Builder
	b.WriteByte('{')
	first := true
	for k, v := range m {
		if !first {
			b.WriteByte(',')
		}
		first = false
		fmt.Fprintf(&b, "%q:%q", k, v)
	}
	b.WriteByte('}')
	return b.String()
}
