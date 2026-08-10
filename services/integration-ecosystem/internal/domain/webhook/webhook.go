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

// Delivery statuses.
const (
	DeliveryPending      = "PENDING"
	DeliveryInFlight     = "IN_FLIGHT"
	DeliveryDelivered    = "DELIVERED"
	DeliveryFailed       = "FAILED"
	DeliveryDeadLettered = "DEAD_LETTERED"
)

// SignatureHeader carries the HMAC. Named to match the inbound convention the
// payments service already uses (X-ZoikoNex-Signature) so operators only have to
// learn one header name.
const SignatureHeader = "X-ZoikoNex-Signature"

// EventIDHeader lets a receiver dedupe without parsing the body (P1-4: events
// dedupe on event_id).
const EventIDHeader = "X-ZoikoNex-Event-Id"

// EventTypeHeader lets a receiver route without parsing the body.
const EventTypeHeader = "X-ZoikoNex-Event-Type"

// DeliveryHeader identifies this specific attempt sequence, for support triage.
const DeliveryHeader = "X-ZoikoNex-Delivery-Id"

// DefaultSignatureTolerance bounds replay of a captured request.
const DefaultSignatureTolerance = 5 * time.Minute

// defaultMaxAttempts and the backoff schedule below. Six attempts over roughly
// half an hour: long enough to ride out a receiver restart, short enough that a
// genuinely dead endpoint dead-letters the same day rather than retrying for a
// week. None of the three architecture documents specified these numbers, so
// they are set here and are configurable per delivery.
const defaultMaxAttempts = 6

// backoffSchedule is the delay before attempt N+1 (index = attempts already made).
// Fixed table rather than a computed curve so the behaviour is obvious in review
// and identical across restarts.
var backoffSchedule = []time.Duration{
	30 * time.Second,
	2 * time.Minute,
	5 * time.Minute,
	15 * time.Minute,
	30 * time.Minute,
}

// Subscription is a tenant's registered listener.
type Subscription struct {
	SubscriptionID      string     `json:"subscription_id"`
	TenantID            string     `json:"tenant_id"`
	BrandID             string     `json:"brand_id"`
	DataResidencyRegion string     `json:"data_residency_region"`
	CallbackURL         string     `json:"callback_url"`
	EventTypes          []string   `json:"event_types"`
	Description         string     `json:"description,omitempty"`
	// SecretHash identifies the secret; SecretCiphertext is the sealed material the
	// dispatcher opens to sign with. Both are json:"-" — neither ever leaves the
	// service in a response body.
	SecretHash       string     `json:"-"`
	SecretCiphertext string     `json:"-"`
	SecretRotatedAt  *time.Time `json:"secret_rotated_at,omitempty"`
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

// Delivery is one (event, subscription) pair and its attempt history.
type Delivery struct {
	DeliveryID          string     `json:"delivery_id"`
	SubscriptionID      string     `json:"subscription_id"`
	TenantID            string     `json:"tenant_id"`
	DataResidencyRegion string     `json:"data_residency_region"`
	EventID             string     `json:"event_id"`
	EventType           string     `json:"event_type"`
	PayloadJSON         string     `json:"payload_json"`
	Status              string     `json:"status"`
	Attempts            int        `json:"attempts"`
	MaxAttempts         int        `json:"max_attempts"`
	NextAttemptAt       time.Time  `json:"next_attempt_at"`
	LastAttemptAt       *time.Time `json:"last_attempt_at,omitempty"`
	ResponseStatus      int        `json:"response_status,omitempty"`
	ResponseSummary     string     `json:"response_summary,omitempty"`
	DLQID               string     `json:"dlq_id,omitempty"`
	CorrelationID       string     `json:"correlation_id,omitempty"`
	CreatedAt           time.Time  `json:"created_at"`
	UpdatedAt           time.Time  `json:"updated_at"`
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
func NewDelivery(subscriptionID, tenantID, region, eventID, eventType, payloadJSON, correlationID string) *Delivery {
	now := time.Now().UTC()
	return &Delivery{
		SubscriptionID:      subscriptionID,
		TenantID:            tenantID,
		DataResidencyRegion: region,
		EventID:             eventID,
		EventType:           eventType,
		PayloadJSON:         payloadJSON,
		Status:              DeliveryPending,
		Attempts:            0,
		MaxAttempts:         defaultMaxAttempts,
		NextAttemptAt:       now,
		CorrelationID:       correlationID,
		CreatedAt:           now,
		UpdatedAt:           now,
	}
}

// RecordSuccess marks a delivery delivered.
func (d *Delivery) RecordSuccess(status int, summary string) {
	now := time.Now().UTC()
	d.Attempts++
	d.Status = DeliveryDelivered
	d.ResponseStatus = status
	d.ResponseSummary = summary
	d.LastAttemptAt = &now
	d.UpdatedAt = now
}

// RecordFailure marks an attempt failed and schedules the next one, or
// dead-letters the delivery when the budget is exhausted.
//
// Returns true when the delivery has been dead-lettered, which is the signal to
// hand it to the DLQ for human replay.
func (d *Delivery) RecordFailure(status int, summary string) (deadLettered bool) {
	now := time.Now().UTC()
	d.Attempts++
	d.ResponseStatus = status
	d.ResponseSummary = summary
	d.LastAttemptAt = &now
	d.UpdatedAt = now

	if d.Attempts >= d.MaxAttempts {
		d.Status = DeliveryDeadLettered
		return true
	}
	d.Status = DeliveryFailed
	d.NextAttemptAt = now.Add(BackoffFor(d.Attempts))
	return false
}

// BackoffFor returns the delay before the next attempt given the number already
// made. Past the end of the schedule it holds at the final interval rather than
// growing without bound.
func BackoffFor(attemptsMade int) time.Duration {
	if attemptsMade <= 0 {
		return backoffSchedule[0]
	}
	if attemptsMade-1 < len(backoffSchedule) {
		return backoffSchedule[attemptsMade-1]
	}
	return backoffSchedule[len(backoffSchedule)-1]
}

// IsRetryableStatus reports whether a receiver's HTTP status is worth retrying.
//
// 4xx means the receiver understood us and objected — retrying an identical
// request will fail identically, so it burns our budget for nothing. The
// exceptions are 408 (they asked us to try again), 425 (too early) and 429
// (rate limited), which are all explicitly temporal.
func IsRetryableStatus(status int) bool {
	switch {
	case status >= 200 && status < 300:
		return false
	case status == 408 || status == 425 || status == 429:
		return true
	case status >= 400 && status < 500:
		return false
	default:
		return true
	}
}
