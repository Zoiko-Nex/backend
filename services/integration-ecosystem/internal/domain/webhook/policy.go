package webhook

import (
	"crypto/rand"
	"errors"
	"math/big"
	"time"
)

// ED-2026-08 §8.1 — recovery window and retry algorithm.
//
//	base        = 30 seconds
//	cap         = 2 hours
//	max_delay   = min(cap, base × 2^(retry_index - 1))
//	next_delay  = Uniform(0, max_delay)        // full jitter
//	deadline    = first_failed_at + 24 hours
//
// The directive rejects the earlier fixed cumulative schedule because a fixed
// table and a jitter formula cannot both be normative (AC-04). This is the one
// algorithm.
const (
	RetryBase      = 30 * time.Second
	RetryCap       = 2 * time.Hour
	RecoveryWindow = 24 * time.Hour

	// AttemptCeiling is a churn guard, NOT a terminator. §8.1: "reaching a
	// ceiling early must not shorten the 24-hour recovery entitlement: the
	// delivery remains queued and receives a final deadline attempt." So when
	// the ceiling is hit the delivery is parked until its deadline rather than
	// dead-lettered early.
	AttemptCeiling = 40
)

// outcome_class values (§7.2). These are the vocabulary the DeliveryAttempt
// record and the SLIs are expressed in.
const (
	OutcomeSuccess = "SUCCESS"
	// OutcomeTransient — worth retrying: 5xx, 408/425/429, timeouts, resets.
	OutcomeTransient = "TRANSIENT"
	// OutcomeConfiguration — the endpoint or its credentials are misconfigured:
	// 401/403/404, and 3xx which §8.3 treats as an endpoint policy violation.
	OutcomeConfiguration = "CONFIGURATION"
	// OutcomeContract — the receiver understood and refused on the merits:
	// 400/405/413/415/422/409. Retrying is pointless.
	OutcomeContract = "CONTRACT"
	// OutcomeTerminal — the endpoint is gone (410) or suspended.
	OutcomeTerminal = "TERMINAL"
	// OutcomeSecurity — egress/SSRF refusal or TLS validation failure. Never
	// retried blindly; alerts.
	OutcomeSecurity = "SECURITY"
	// OutcomeParked — held without consuming the recovery entitlement.
	OutcomeParked = "PARKED"
)

// Action is what the dispatcher does after an attempt.
type Action string

const (
	// ActionSucceeded — stop retrying this delivery instance.
	ActionSucceeded Action = "SUCCEEDED"
	// ActionRetry — schedule another attempt within the recovery window.
	ActionRetry Action = "RETRY"
	// ActionRetrySparse — retry, but only occasionally: §8.3 requires 401/403 to
	// alert immediately and retry sparsely, because hammering an endpoint whose
	// credentials are wrong achieves nothing and looks like an attack.
	ActionRetrySparse Action = "RETRY_SPARSE"
	// ActionPark — stop automatic retries and hold for operator/tenant action.
	ActionPark Action = "PARK"
	// ActionSuspendEndpoint — park and take the subscription out of service.
	ActionSuspendEndpoint Action = "SUSPEND_ENDPOINT"
)

// Classification is the full §8.3 verdict for one attempt.
type Classification struct {
	OutcomeClass string
	Action       Action
	// HonorRetryAfter permits the receiver's Retry-After to override backoff,
	// capped by the deadline (§8.3 for 408/425/429 and 503).
	HonorRetryAfter bool
	// Alert marks outcomes the directive requires be surfaced immediately.
	Alert bool
	Note  string
}

// ClassifyStatus implements the §8.3 HTTP / transport outcome taxonomy.
//
// consecutive410 is the count INCLUDING this response, because §8.3 suspends the
// endpoint only after three consecutive 410s.
func ClassifyStatus(status int, consecutive410 int) Classification {
	switch {
	case status >= 200 && status < 300:
		return Classification{OutcomeClass: OutcomeSuccess, Action: ActionSucceeded}

	case status >= 300 && status < 400:
		// Never followed. A redirect from a validated host is how an SSRF gets
		// past address validation, so it is a policy violation, not a hint.
		return Classification{
			OutcomeClass: OutcomeConfiguration, Action: ActionRetry, Alert: true,
			Note: "endpoint answered with a redirect, which is never followed; register the final URL", // ED-2026-08 §8.3
		}

	case status == 401 || status == 403:
		return Classification{
			OutcomeClass: OutcomeConfiguration, Action: ActionRetrySparse, Alert: true,
			Note: "endpoint rejected our credentials; retrying sparsely pending tenant repair",
		}

	case status == 404:
		return Classification{
			OutcomeClass: OutcomeConfiguration, Action: ActionRetry, Alert: true,
			Note: "endpoint not found; will park at deadline if unresolved",
		}

	case status == 408 || status == 425 || status == 429:
		return Classification{
			OutcomeClass: OutcomeTransient, Action: ActionRetry, HonorRetryAfter: true,
		}

	case status == 410:
		if consecutive410 >= 3 {
			return Classification{
				OutcomeClass: OutcomeTerminal, Action: ActionSuspendEndpoint, Alert: true,
				Note: "three consecutive 410 responses: endpoint retired, tenant reconfirmation required",
			}
		}
		return Classification{
			OutcomeClass: OutcomeTerminal, Action: ActionRetry, Alert: true,
			Note: "410 Gone; suspending after three consecutive",
		}

	case status == 409:
		// §8.3: default permanent unless the endpoint contract declares a safe
		// retry semantic. We have no such declaration, so permanent.
		return Classification{
			OutcomeClass: OutcomeContract, Action: ActionPark, Alert: true,
			Note: "409 treated as permanent absent a declared safe retry semantic",
		}

	case status >= 400 && status < 500:
		// 400/405/413/415/422 and every other semantic 4xx. §8.3: do not
		// hot-loop; park immediately or after one confirmation attempt.
		return Classification{
			OutcomeClass: OutcomeContract, Action: ActionPark, Alert: true,
			Note: "semantic 4xx: receiver understood and refused; retry would repeat",
		}

	case status >= 500:
		return Classification{
			OutcomeClass: OutcomeTransient, Action: ActionRetry,
			// §8.3 honours Retry-After on 503 specifically.
			HonorRetryAfter: status == 503,
		}

	default:
		return Classification{OutcomeClass: OutcomeTransient, Action: ActionRetry}
	}
}

// ClassifyTransportError implements the transport rows of §8.3.
//
// isSecurity should be egress.IsSecurityFailure(err); isTLS should report a
// certificate/hostname validation failure. Both are SECURITY, and §8.3 forbids
// an insecure fallback — the delivery waits for a configuration change instead.
func ClassifyTransportError(isSecurity, isTLS, isTimeout, isCancelled bool) Classification {
	switch {
	case isSecurity:
		return Classification{
			OutcomeClass: OutcomeSecurity, Action: ActionPark, Alert: true,
			Note: "egress policy refused the destination address", // ED-2026-08 §9.1
		}
	case isTLS:
		return Classification{
			OutcomeClass: OutcomeSecurity, Action: ActionRetry, Alert: true,
			Note: "TLS certificate validation failed; fix the endpoint's certificate (there is no insecure fallback)", // ED-2026-08 §8.3
		}
	case isCancelled:
		return Classification{OutcomeClass: OutcomeTransient, Action: ActionRetry,
			Note: "cancelled during shutdown"}
	case isTimeout:
		return Classification{OutcomeClass: OutcomeTransient, Action: ActionRetry,
			Note: "endpoint did not respond in time"}
	default:
		// DNS / connect / read / reset.
		return Classification{OutcomeClass: OutcomeTransient, Action: ActionRetry}
	}
}

// jitterSource is indirected so tests can make the full-jitter delay
// deterministic. Production uses crypto/rand — a predictable retry schedule
// across a fleet is precisely the thundering herd jitter exists to avoid.
var jitterSource = func(maxNanos int64) int64 {
	if maxNanos <= 0 {
		return 0
	}
	n, err := rand.Int(rand.Reader, big.NewInt(maxNanos))
	if err != nil {
		// Degrade to the full delay rather than to zero: retrying immediately
		// would be worse than retrying late.
		return maxNanos
	}
	return n.Int64()
}

// NextDelay returns the §8.1 full-jitter delay before the next attempt.
// retryIndex starts at 1 for the first retry after the initial attempt.
func NextDelay(retryIndex int) time.Duration {
	if retryIndex < 1 {
		retryIndex = 1
	}
	maxDelay := RetryBase
	for i := 1; i < retryIndex; i++ {
		maxDelay *= 2
		if maxDelay >= RetryCap {
			maxDelay = RetryCap
			break
		}
	}
	return time.Duration(jitterSource(int64(maxDelay)))
}

// SparseDelay is the interval for ActionRetrySparse. Deliberately near the cap:
// an endpoint whose credentials are wrong needs a human, not another request in
// thirty seconds.
func SparseDelay() time.Duration { return RetryCap }

// Deadline is the end of the recovery entitlement.
func Deadline(firstFailedAt time.Time) time.Time {
	return firstFailedAt.UTC().Add(RecoveryWindow)
}

// ErrPayloadErased is returned when a replay is requested for a payload that has
// been erased under the v3.0 erasure-propagation mechanism (§8.4). The platform
// must refuse rather than fabricate an empty business event.
var ErrPayloadErased = errors.New("PAYLOAD_UNAVAILABLE_ERASURE: the canonical payload has been erased and cannot be replayed")

// DefaultReplayRetentionDays is the §8.4 default. It is a ceiling subject to the
// controlling v3.0 retention class, tenant policy, jurisdiction, legal hold or
// contract — never an entitlement to retain personal data longer than lawful.
const DefaultReplayRetentionDays = 30
