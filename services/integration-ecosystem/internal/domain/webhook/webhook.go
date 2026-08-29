// Package webhook is outbound event delivery: ZoikoNex -> tenant.
//
// Shape follows the TMF688 Event Management hub/listener pattern the Gap Analysis
// pack cites in Appendix C — a consumer registers a callback URL with an optional
// event-type filter, gets a subscription id back, and receives POSTed events.
//
// Do not confuse the direction. Inbound provider webhooks (Stripe telling us a
// payment settled) are verified in the payments service at
// POST /v1/webhooks/{provider}. This package is the mirror image: we are the
// sender, so we sign, we retry, and we own the delivery problem.
package webhook

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var (
	ErrCallbackRequired    = errors.New("callback_url is required")
	ErrCallbackNotHTTPS    = errors.New("callback_url must use https")
	ErrCallbackNotAbsolute = errors.New("callback_url must be an absolute URL with a host")
	ErrCallbackUserinfo    = errors.New("callback_url must not embed credentials")
	ErrInvalidStatus       = errors.New("invalid subscription status")
	ErrSubscriptionPaused  = errors.New("subscription is not active")
	ErrEmptySecret         = errors.New("signing secret is empty")
	ErrSignatureMalformed  = errors.New("signature header is malformed")
	ErrSignatureStale      = errors.New("signature timestamp is outside the tolerance window")
	ErrSignatureMismatch   = errors.New("signature does not match")
)

// Subscription statuses.
const (
	StatusActive   = "ACTIVE"
	StatusPaused   = "PAUSED"
	StatusDisabled = "DISABLED"
)

// Delivery statuses. PARKED and SUSPENDED come from ED-2026-08 §8.3: a contract
// failure or a retired endpoint stops automatic retries without discarding the
// event, which is distinct from exhausting the recovery window.
const (
	DeliveryPending      = "PENDING"
	DeliveryInFlight     = "IN_FLIGHT"
	DeliveryDelivered    = "DELIVERED"
	DeliveryFailed       = "FAILED"
	DeliveryDeadLettered = "DEAD_LETTERED"
	DeliveryParked       = "PARKED"
	DeliverySuspended    = "SUSPENDED"
)

// Versioned transport headers per ED-2026-08 §9.2. The timestamp is sent
// separately as well as inside the signed material, and the key id tells a
// consumer which secret produced the signature during a rotation overlap.
const SignatureHeader = "X-ZoikoNex-Signature"

// TimestampHeader is the §9.2 explicit transport timestamp.
const TimestampHeader = "X-ZoikoNex-Timestamp"

// SigningKeyHeader identifies which signing key was used (§9.2).
const SigningKeyHeader = "X-ZoikoNex-Signing-Key-Id"

// EventIDHeader lets a receiver dedupe without parsing the body (P1-4: events
// dedupe on event_id).
const EventIDHeader = "X-ZoikoNex-Event-Id"

// EventTypeHeader lets a receiver route without parsing the body.
const EventTypeHeader = "X-ZoikoNex-Event-Type"

// DeliveryHeader identifies this specific attempt sequence, for support triage.
const DeliveryHeader = "X-ZoikoNex-Delivery-Id"

// DefaultSignatureTolerance is the §9.2 consumer replay-tolerance window.
const DefaultSignatureTolerance = 5 * time.Minute

// The retry schedule lives in policy.go. It was previously a fixed table of six
// attempts over half an hour, invented here because no document specified one.
// ED-2026-08 §8.1 replaced that with a 24-hour full-jitter algorithm, and AC-04
// records why a fixed table and a jitter formula cannot both be normative.

// Subscription is a tenant's registered listener.
type Subscription struct {
	SubscriptionID      string   `json:"subscription_id"`
	TenantID            string   `json:"tenant_id"`
	BrandID             string   `json:"brand_id"`
	DataResidencyRegion string   `json:"data_residency_region"`
	CallbackURL         string   `json:"callback_url"`
	EventTypes          []string `json:"event_types"`
	Description         string   `json:"description,omitempty"`
	// SecretHash identifies the secret; SecretCiphertext is the sealed material the
	// dispatcher opens to sign with. Both are json:"-" — neither ever leaves the
	// service in a response body.
	SecretHash       string     `json:"-"`
	SecretCiphertext string     `json:"-"`
	SecretRotatedAt  *time.Time `json:"secret_rotated_at,omitempty"`
	// SigningKeyID is sent alongside the signature so a consumer knows which key
	// produced it (§9.2 versioned transport headers).
	SigningKeyID string `json:"signing_key_id"`
	// Previous secret, retained for the §9.2 overlapping rotation window so a
	// tenant can migrate without verification downtime.
	PrevSecretHash       string     `json:"-"`
	PrevSecretCiphertext string     `json:"-"`
	PrevSigningKeyID     string     `json:"prev_signing_key_id,omitempty"`
	PrevSecretExpiresAt  *time.Time `json:"prev_secret_expires_at,omitempty"`

	// EndpointVersion increments on any material endpoint change, so a
	// DeliveryAttempt records which configuration it was made against (§7.2).
	EndpointVersion int `json:"endpoint_version"`
	// Consecutive410 drives the §8.3 three-strike endpoint retirement.
	Consecutive410 int `json:"consecutive_410"`
	// ReplayRetentionDays is the §8.4 window, defaulting to 30 but overridable
	// downward by retention class, tenant policy or jurisdiction.
	ReplayRetentionDays int        `json:"replay_retention_days"`
	SuspendedReason     string     `json:"suspended_reason,omitempty"`
	Status              string     `json:"status"`
	ConsecutiveFailures int        `json:"consecutive_failures"`
	LastSuccessAt       *time.Time `json:"last_success_at,omitempty"`
	LastFailureAt       *time.Time `json:"last_failure_at,omitempty"`
	LastFailureReason   string     `json:"last_failure_reason,omitempty"`
	CorrelationID       string     `json:"correlation_id,omitempty"`
	CreatedAt           time.Time  `json:"created_at"`
	UpdatedAt           time.Time  `json:"updated_at"`
	Version             int        `json:"version"`
}

// Delivery is one (event, subscription) pair and its recovery state.
//
// Note what it does NOT contain: transport signature, transport timestamp, HTTP
// response detail per attempt, latency, breaker state. ED-2026-08 §7.1 requires
// those to live on DeliveryAttempt, not on the event or the delivery — that
// separation is what structurally prevents the envelope fork DEF-02 describes.
type Delivery struct {
	DeliveryID          string `json:"delivery_id"`
	SubscriptionID      string `json:"subscription_id"`
	TenantID            string `json:"tenant_id"`
	DataResidencyRegion string `json:"data_residency_region"`
	EventID             string `json:"event_id"`
	EventType           string `json:"event_type"`
	// PayloadJSON is the canonical event body, opaque to this layer. The
	// delivery subsystem never parses or reshapes it — whatever the locked v3.0
	// envelope defines is what is transmitted, byte for byte, on every attempt.
	PayloadJSON     string     `json:"payload_json"`
	Status          string     `json:"status"`
	Attempts        int        `json:"attempts"`
	MaxAttempts     int        `json:"max_attempts"`
	EndpointVersion int        `json:"endpoint_version"`
	NextAttemptAt   time.Time  `json:"next_attempt_at"`
	LastAttemptAt   *time.Time `json:"last_attempt_at,omitempty"`
	ResponseStatus  int        `json:"response_status,omitempty"`
	ResponseSummary string     `json:"response_summary,omitempty"`

	// §8.1 recovery entitlement. The 24-hour window is a deadline, not an
	// attempt budget: an attempt ceiling may curb scheduler churn but must never
	// shorten the entitlement.
	FirstFailedAt    *time.Time `json:"first_failed_at,omitempty"`
	DeadlineAt       *time.Time `json:"deadline_at,omitempty"`
	FinalAttemptMade bool       `json:"final_attempt_made"`

	// §7.2 / §8.3
	OutcomeClass   string `json:"outcome_class,omitempty"`
	ParkedReason   string `json:"parked_reason,omitempty"`
	Consecutive410 int    `json:"consecutive_410"`

	// §8.4 retention and erasure
	PayloadErased      bool       `json:"payload_erased"`
	PayloadErasedAt    *time.Time `json:"payload_erased_at,omitempty"`
	RetentionExpiresAt *time.Time `json:"retention_expires_at,omitempty"`

	DLQID         string    `json:"dlq_id,omitempty"`
	CorrelationID string    `json:"correlation_id,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// DeliveryAttempt is the ED-2026-08 §7.2 minimum record: one row per attempt.
type DeliveryAttempt struct {
	AttemptID           string     `json:"attempt_id"`
	DeliveryID          string     `json:"delivery_id"`
	EventID             string     `json:"event_id"`
	TenantID            string     `json:"tenant_id"`
	SubscriptionID      string     `json:"subscription_id"`
	EndpointVersion     int        `json:"endpoint_version"`
	AttemptNo           int        `json:"attempt_no"`
	ScheduledAt         time.Time  `json:"scheduled_at"`
	StartedAt           *time.Time `json:"started_at,omitempty"`
	CompletedAt         *time.Time `json:"completed_at,omitempty"`
	OutcomeClass        string     `json:"outcome_class"`
	HTTPStatus          int        `json:"http_status,omitempty"`
	LatencyMs           int        `json:"latency_ms,omitempty"`
	NetworkErrorClass   string     `json:"network_error_class,omitempty"`
	BreakerState        string     `json:"breaker_state,omitempty"`
	ResponseFingerprint string     `json:"response_fingerprint,omitempty"`
	SigningKeyID        string     `json:"signing_key_id,omitempty"`
	EvidenceRef         string     `json:"evidence_ref,omitempty"`
	CorrelationID       string     `json:"correlation_id,omitempty"`
	CreatedAt           time.Time  `json:"created_at"`
}

// ValidateCallbackURL enforces the transport rules for a listener endpoint.
// allowInsecure exists only so local development can register an http://
// endpoint; it must never be enabled in a deployed environment.
func ValidateCallbackURL(raw string, allowInsecure bool) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ErrCallbackRequired
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrCallbackNotAbsolute, err.Error())
	}
	if u.Host == "" {
		return ErrCallbackNotAbsolute
	}
	// Credentials in the URL would end up in our delivery log and in the
	// receiver's access logs.
	if u.User != nil {
		return ErrCallbackUserinfo
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		if allowInsecure {
			return nil
		}
		return ErrCallbackNotHTTPS
	default:
		return ErrCallbackNotHTTPS
	}
}

// NewSecret mints a signing secret. Returned once to the caller; what is
// persisted is its hash plus an AES-GCM-sealed copy (see repository/secretseal) —
// the sealed copy is unavoidable because the dispatcher must be able to sign, and
// a hash cannot produce an HMAC.
func NewSecret() (plaintext, hash string, err error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", err
	}
	plaintext = "whsec_" + hex.EncodeToString(buf)
	return plaintext, HashSecret(plaintext), nil
}

// MinSecretLength is the floor for a tenant-supplied signing secret.
//
// A generated secret carries 256 bits. A tenant choosing its own trades some of
// that for being able to configure both sides from its own secret manager, but
// the signature is the only thing standing between a delivery and a forgery, so
// a guessable value is refused rather than accepted with a warning.
const MinSecretLength = 20

// ErrWeakSecret is returned for a supplied secret that is too short or too
// repetitive to resist guessing.
var ErrWeakSecret = errors.New("verify token must be at least 20 characters and contain at least 8 distinct characters")

// ValidateSecret checks a tenant-supplied signing secret. An empty value is not
// an error here: callers treat it as "generate one for me".
func ValidateSecret(secret string) error {
	if secret == "" {
		return nil
	}
	if len(secret) < MinSecretLength {
		return ErrWeakSecret
	}
	distinct := map[rune]struct{}{}
	for _, r := range secret {
		distinct[r] = struct{}{}
	}
	// Rejects "aaaa…" and "abababab…", which clear a length check but not a
	// dictionary attack.
	if len(distinct) < 8 {
		return ErrWeakSecret
	}
	return nil
}

// SecretFrom returns the plaintext and hash for a signing secret: the supplied
// one when a tenant brought its own, a freshly generated one otherwise. Keeping
// both paths here means the hashing is identical either way.
func SecretFrom(supplied string) (plaintext, hash string, err error) {
	if supplied == "" {
		return NewSecret()
	}
	if err := ValidateSecret(supplied); err != nil {
		return "", "", err
	}
	return supplied, HashSecret(supplied), nil
}

// HashSecret is the at-rest representation of a signing secret.
func HashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// Sign produces the value for SignatureHeader.
//
// Format: "t=<unix>,v1=<hex hmac-sha256>" over "<unix>.<raw body>".
//
// The timestamp is inside the signed material, which is the part that matters:
// signing the body alone would let anyone who captured one delivery replay it
// forever. A receiver checks the age of t before comparing the digest.
func Sign(secret string, body []byte, at time.Time) (string, error) {
	if secret == "" {
		return "", ErrEmptySecret
	}
	ts := strconv.FormatInt(at.UTC().Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts))
	mac.Write([]byte("."))
	mac.Write(body)
	return "t=" + ts + ",v1=" + hex.EncodeToString(mac.Sum(nil)), nil
}

// Verify checks a signature header against a body. It lives here, next to Sign,
// so the algorithm has exactly one definition — and so the reference
// implementation we hand to tenants is the same code we test.
func Verify(secret string, body []byte, header string, now time.Time, tolerance time.Duration) error {
	if secret == "" {
		return ErrEmptySecret
	}
	var tsStr, sig string
	for _, part := range strings.Split(header, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch k {
		case "t":
			tsStr = v
		case "v1":
			sig = v
		}
	}
	if tsStr == "" || sig == "" {
		return ErrSignatureMalformed
	}
	unix, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return ErrSignatureMalformed
	}
	if tolerance > 0 {
		age := now.UTC().Sub(time.Unix(unix, 0).UTC())
		if age < 0 {
			age = -age
		}
		if age > tolerance {
			return ErrSignatureStale
		}
	}
	expected, err := Sign(secret, body, time.Unix(unix, 0))
	if err != nil {
		return err
	}
	_, expectedSig, _ := strings.Cut(expected, "v1=")
	// Constant time: a byte-by-byte comparison leaks the digest one byte at a
	// time to an attacker who can measure response latency.
	if subtle.ConstantTimeCompare([]byte(expectedSig), []byte(sig)) != 1 {
		return ErrSignatureMismatch
	}
	return nil
}

// MatchesSecret reports whether a presented secret is the one registered.
func (s *Subscription) MatchesSecret(presented string) bool {
	return subtle.ConstantTimeCompare([]byte(s.SecretHash), []byte(HashSecret(presented))) == 1
}

// WantsEvent reports whether this subscription should receive an event type.
// An empty filter means "everything", which is the TMF688 default for a hub
// registered without a query.
func (s *Subscription) WantsEvent(eventType string) bool {
	if s.Status != StatusActive {
		return false
	}
	if len(s.EventTypes) == 0 {
		return true
	}
	for _, t := range s.EventTypes {
		if t == eventType {
			return true
		}
		// Trailing-wildcard prefix match, e.g. "billing.*" covers
		// "billing.invoice.generated.v1". Exact match is checked first so a
		// literal type never pays for the string scan.
		if prefix, ok := strings.CutSuffix(t, "*"); ok && strings.HasPrefix(eventType, prefix) {
			return true
		}
	}
	return false
}

// NewDelivery builds a pending delivery for an event, due immediately.
//
// retentionDays comes from the subscription (§8.4). endpointVersion pins which
// endpoint configuration this delivery belongs to (§7.2).
func NewDelivery(subscriptionID, tenantID, region, eventID, eventType, payloadJSON, correlationID string, endpointVersion, retentionDays int) *Delivery {
	now := time.Now().UTC()
	if retentionDays <= 0 {
		retentionDays = DefaultReplayRetentionDays
	}
	if endpointVersion <= 0 {
		endpointVersion = 1
	}
	retentionExpiry := now.AddDate(0, 0, retentionDays)
	return &Delivery{
		SubscriptionID:      subscriptionID,
		TenantID:            tenantID,
		DataResidencyRegion: region,
		EventID:             eventID,
		EventType:           eventType,
		PayloadJSON:         payloadJSON,
		Status:              DeliveryPending,
		Attempts:            0,
		// Churn guard only. §8.1 forbids it shortening the 24-hour entitlement.
		MaxAttempts:        AttemptCeiling,
		EndpointVersion:    endpointVersion,
		NextAttemptAt:      now,
		RetentionExpiresAt: &retentionExpiry,
		CorrelationID:      correlationID,
		CreatedAt:          now,
		UpdatedAt:          now,
	}
}

// ApplyOutcome folds an attempt's classification into the delivery and schedules
// what happens next, per ED-2026-08 §8.1 and §8.3.
//
// The rules it implements, in the order they bind:
//
//  1. Success is terminal for the delivery instance.
//  2. The first failure starts the clock: deadline = first_failed_at + 24h.
//  3. A CONTRACT or SECURITY-park outcome stops automatic retries immediately —
//     retrying a 422 or a blocked destination repeats the same answer.
//  4. Three consecutive 410s suspend the endpoint.
//  5. Otherwise retry with full jitter, honouring Retry-After when the taxonomy
//     permits, always capped by the deadline.
//  6. If the next delay would cross the deadline, schedule exactly one final
//     attempt AT the deadline rather than giving up early.
//  7. The attempt ceiling parks until the deadline; it never dead-letters early.
//
// Returns terminal=true when the delivery has reached a state that should be
// handed to the DLQ for human recovery.
func (d *Delivery) ApplyOutcome(c Classification, status int, summary string, now time.Time, retryAfter time.Duration) (terminal bool) {
	now = now.UTC()
	d.Attempts++
	d.ResponseStatus = status
	d.ResponseSummary = summary
	d.OutcomeClass = c.OutcomeClass
	d.LastAttemptAt = &now
	d.UpdatedAt = now

	if status == 410 {
		d.Consecutive410++
	} else if status != 0 {
		d.Consecutive410 = 0
	}

	if c.Action == ActionSucceeded {
		d.Status = DeliveryDelivered
		return false
	}

	// Start the recovery entitlement on the first failure.
	if d.FirstFailedAt == nil {
		first := now
		d.FirstFailedAt = &first
		deadline := Deadline(first)
		d.DeadlineAt = &deadline
	}
	deadline := now
	if d.DeadlineAt != nil {
		deadline = *d.DeadlineAt
	}

	switch c.Action {
	case ActionSuspendEndpoint:
		d.Status = DeliverySuspended
		d.ParkedReason = c.Note
		return true
	case ActionPark:
		d.Status = DeliveryParked
		d.ParkedReason = c.Note
		return true
	}

	// Past the deadline: one final attempt is owed, then dead-letter.
	if !now.Before(deadline) {
		if d.FinalAttemptMade {
			d.Status = DeliveryDeadLettered
			d.ParkedReason = "24-hour recovery window exhausted"
			return true
		}
		d.FinalAttemptMade = true
		d.Status = DeliveryFailed
		d.NextAttemptAt = now
		return false
	}

	delay := NextDelay(d.Attempts)
	if c.Action == ActionRetrySparse {
		delay = SparseDelay()
	}
	// Retry-After only where the taxonomy allows it, and never beyond the
	// deadline (§8.3).
	if c.HonorRetryAfter && retryAfter > 0 {
		delay = retryAfter
	}

	// Churn guard: stop scheduling intermediate attempts but keep the
	// entitlement — wait for the deadline and take the final attempt there.
	if d.Attempts >= d.MaxAttempts {
		d.Status = DeliveryFailed
		d.NextAttemptAt = deadline
		return false
	}

	next := now.Add(delay)
	if !next.Before(deadline) {
		// Would overshoot: land exactly on the deadline instead of abandoning.
		d.Status = DeliveryFailed
		d.NextAttemptAt = deadline
		return false
	}

	d.Status = DeliveryFailed
	d.NextAttemptAt = next
	return false
}

// Defer re-queues a delivery without consuming an attempt or touching the
// recovery deadline. Used when the circuit breaker is OPEN, a bulkhead is full,
// or the subscription is paused — §8.2: "Breaker state never deletes events."
func (d *Delivery) Defer(until time.Time, reason string) {
	d.Status = DeliveryPending
	d.NextAttemptAt = until.UTC()
	d.ResponseSummary = reason
	d.UpdatedAt = time.Now().UTC()
}

// CanReplay reports whether a manual replay may transmit the retained canonical
// body (§8.4). A replay of erased content must be refused, not fabricated.
func (d *Delivery) CanReplay(now time.Time) error {
	if d.PayloadErased || d.PayloadJSON == "" {
		return ErrPayloadErased
	}
	if d.RetentionExpiresAt != nil && now.UTC().After(*d.RetentionExpiresAt) {
		return ErrPayloadErased
	}
	return nil
}
