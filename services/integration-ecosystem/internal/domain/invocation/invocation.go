// Package invocation is the outbound call ledger: one record per attempt made
// against a third-party provider through a connector.
//
// It exists so that "did ZoikoNex actually call the provider, when, and what did
// it say" is answerable from the database rather than from log grepping. Bodies
// are never recorded — provider payloads routinely carry PII and card-adjacent
// data (P0-7, P1-14) — only sizes, status, timing and a truncated error string.
package invocation

import (
	"context"
	"time"
)

// Outcomes. These are deliberately coarser than HTTP status codes: the question
// a support engineer asks is "whose fault was it", not "what number came back".
const (
	// OutcomeSuccess — provider returned a 2xx.
	OutcomeSuccess = "SUCCESS"
	// OutcomeProviderError — we reached the provider and it returned non-2xx.
	OutcomeProviderError = "PROVIDER_ERROR"
	// OutcomeTimeout — the connector's timeout elapsed with no response.
	OutcomeTimeout = "TIMEOUT"
	// OutcomeTransportError — DNS, TLS, connection reset: never reached the provider.
	OutcomeTransportError = "TRANSPORT_ERROR"
	// OutcomeRateLimited — our own per-connector limiter refused the call, so it
	// never left the process. Distinct from a provider 429, which is a
	// PROVIDER_ERROR, because the fix is different.
	OutcomeRateLimited = "RATE_LIMITED"
	// OutcomeRejected — refused before dialling: connector inactive, operation
	// uncertified, missing credential, bad parameters.
	OutcomeRejected = "REJECTED"
	// OutcomePending — the provider accepted the request but has not applied it
	// yet (Nexus "100" with status INPROGRESS). A callback or status query
	// completes it; nothing may bill against it before then.
	OutcomePending = "PENDING"
	// OutcomeProviderRejected — the provider answered with a business refusal,
	// often under HTTP 200. The effect was not applied.
	OutcomeProviderRejected = "PROVIDER_REJECTED"
	// OutcomeOutcomeUnknown — a write whose effect cannot be determined. It must
	// be resolved by querying provider state, never by retrying (INT-API-016).
	OutcomeOutcomeUnknown = "OUTCOME_UNKNOWN"
)

// LoginFailedFormat is the error a call is REJECTED with when the provider
// login that precedes it fails (JWT password grant). LoginFailedPattern is the
// SQL LIKE pattern that finds those rows in the ledger, for alerting: a
// credential problem presents as every call failing at once (RUNBOOK §8.6).
// They are defined together so the two cannot drift apart.
const (
	LoginFailedFormat  = "login to %s failed: %w"
	LoginFailedPattern = "login to % failed:%"
)

// ProviderSuspendedMessage is the error a call is REJECTED with when the
// gateway's circuit breaker or concurrency bulkhead refuses it before
// dispatch; ProviderSuspendedFormat appends the breaker state. The two
// patterns tell the cases apart in the ledger, for alerting (RUNBOOK §8.6):
// a breaker OPEN or HALF_OPEN means the provider is failing, CLOSED means the
// bulkhead was full. Defined together so the summary and the patterns cannot
// drift apart.
const (
	ProviderSuspendedMessage = "provider calls suspended by the circuit breaker or concurrency bulkhead; nothing was sent"
	ProviderSuspendedFormat  = "%w (breaker %s)"
	BreakerOpenPattern       = ProviderSuspendedMessage + " (breaker %OPEN)"
	BulkheadFullPattern      = ProviderSuspendedMessage + " (breaker CLOSED)"
)

// maxErrorSummary bounds what we keep of a provider error.
const maxErrorSummary = 500

// Record is one outbound attempt sequence (including its retries).
type Record struct {
	InvocationID        string    `json:"invocation_id"`
	ConnectorID         string    `json:"connector_id"`
	TenantID            string    `json:"tenant_id"`
	BrandID             string    `json:"brand_id"`
	DataResidencyRegion string    `json:"data_residency_region"`
	OperationName       string    `json:"operation_name"`
	ProviderName        string    `json:"provider_name"`
	HTTPMethod          string    `json:"http_method"`
	RequestURL          string    `json:"request_url"`
	RequestBytes        int       `json:"request_bytes"`
	ResponseStatus      int       `json:"response_status,omitempty"`
	ResponseBytes       int       `json:"response_bytes"`
	Attempts            int       `json:"attempts"`
	DurationMs          int       `json:"duration_ms"`
	Outcome             string    `json:"outcome"`
	ErrorSummary        string    `json:"error_summary,omitempty"`
	DLQID               string    `json:"dlq_id,omitempty"`
	IdempotencyKey      string    `json:"idempotency_key,omitempty"`
	CorrelationID       string    `json:"correlation_id,omitempty"`
	CreatedAt           time.Time `json:"created_at"`

	// What the provider said, when its answer could be read (migration 000023).
	ProviderResultCode    string   `json:"provider_result_code,omitempty"`
	ProviderResultClass   string   `json:"provider_result_class,omitempty"`
	ProviderWarningCodes  []string `json:"provider_warning_codes,omitempty"`
	ProviderTransactionID string   `json:"provider_transaction_id,omitempty"`
	// IsUAT marks a call made in UAT on production (ZN-INT-IDD-001 §15). It was a
	// real provider call; billing and revenue assurance must not treat it as a
	// customer's.
	IsUAT bool `json:"is_uat"`
}

// ellipsis marks a truncated summary. It is multi-byte, so its own length has to
// be reserved in the budget below.
const ellipsis = "…"

// TruncateError bounds an error string to what the column accepts, cutting on a
// rune boundary so a multi-byte character is never split into invalid UTF-8.
func TruncateError(s string) string {
	if len(s) <= maxErrorSummary {
		return s
	}
	budget := maxErrorSummary - len(ellipsis)
	out := make([]rune, 0, len(s))
	size := 0
	for _, r := range s {
		rl := len(string(r))
		if size+rl > budget {
			break
		}
		out = append(out, r)
		size += rl
	}
	return string(out) + ellipsis
}

// Repository persists invocation records. Reads are tenant-scoped from context.
type Repository interface {
	Create(ctx context.Context, r *Record) error
	List(ctx context.Context, connectorID string, limit int) ([]Record, error)
}

// Idempotency-key claim states.
const (
	KeyInFlight  = "IN_FLIGHT"
	KeyCompleted = "COMPLETED"
)

// KeyClaim is the record of the first request made with an Idempotency-Key.
type KeyClaim struct {
	Fingerprint  string
	State        string
	InvocationID string
	ResultJSON   []byte
	ErrorMessage string
	// CreatedAt is when the key was claimed. A claim still IN_FLIGHT long after
	// any request could still be running was left by a stopped process; zero
	// means unknown and is treated as still in progress.
	CreatedAt time.Time
}

// KeyStore makes one provider call per Idempotency-Key, across replicas.
// Tenant comes from context.
type KeyStore interface {
	// Claim takes the key for this request. It returns nil when the caller now
	// holds the key, or the existing claim when another request made first.
	Claim(ctx context.Context, connectorID, key, fingerprint string) (*KeyClaim, error)
	// Complete records the result the claimant's caller was given.
	Complete(ctx context.Context, connectorID, key, invocationID string, resultJSON []byte, errorMessage string) error
	// Release gives up a claim whose request never reached the provider.
	Release(ctx context.Context, connectorID, key string) error
}

// OperationRef names one registered operation of one connector.
type OperationRef struct {
	ConnectorID   string
	OperationName string
}

// OutcomeRow is one ledger row's final outcome: the outcome a provider
// callback completed it with when that is final, else the recorded one.
type OutcomeRow struct {
	InvocationID string
	Outcome      string
	ErrorSummary string
}
