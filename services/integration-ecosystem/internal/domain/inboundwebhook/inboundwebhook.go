// Package inboundwebhook implements the §17.1 receipt rules: an inbound webhook
// is untrusted until its source signature, replay window, schema and tenant
// resolution have all passed (INT-WHK-001).
//
// The verification and resolution logic lives here, away from HTTP and away from
// the database, because it is the part that has to be right. Everything it needs
// is passed in: the raw bytes, the header, the endpoint's own secret, and the
// routing table for the connection.
package inboundwebhook

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// SignatureScheme identifies how a provider signs its webhooks.
//
// INT-WHK-002 requires verification "exactly according to the registered
// provider contract". There is no single scheme every provider has agreed to,
// so the scheme is configuration on the endpoint rather than an assumption in
// the code. The previous receiver assumed one house scheme — HMAC-SHA256 over
// the body with no timestamp — which no real provider sends, so it could only
// ever have verified traffic ZoikoNex signed itself.
type SignatureScheme string

const (
	// SchemeStripeV1 is Stripe's scheme: a Stripe-Signature header of
	// "t=<unix>,v1=<hex>,v1=<hex>...", where each v1 is HMAC-SHA256 over
	// "<t>.<raw body>". Multiple v1 values appear during a secret rotation and
	// any one matching is a pass.
	SchemeStripeV1 SignatureScheme = "STRIPE_V1"

	// SchemeZoikoNexHMACV1 is the scheme ZoikoNex itself signs with, for
	// partners that implement our contract rather than the other way round.
	// Format matches domain/webhook.Sign: "t=<unix>,v1=<hex>".
	SchemeZoikoNexHMACV1 SignatureScheme = "ZOIKONEX_HMAC_V1"
)

// ConnectionMode mirrors the §8 connection modes.
type ConnectionMode string

const (
	ModeDedicatedTenant ConnectionMode = "DEDICATED_TENANT"
	ModeSharedPartner   ConnectionMode = "SHARED_PARTNER_MULTI_TENANT"
)

// DefaultTolerance is the INT-WHK-004 replay window.
const DefaultTolerance = 5 * time.Minute

// Rejections. Each maps to a distinct operator-visible outcome: the signature
// failures quarantine as security signals (INT-WHK-003), the tenancy failures
// quarantine as tenancy signals (INT-TEN-004), and neither is replayable from an
// ordinary DLQ.
var (
	ErrNoSignature         = errors.New("inbound webhook carries no signature header")
	ErrSignatureMalformed  = errors.New("signature header is malformed for the endpoint scheme")
	ErrSignatureStale      = errors.New("signature timestamp is outside the tolerance window")
	ErrSignatureMismatch   = errors.New("signature does not match the endpoint secret")
	ErrUnknownScheme       = errors.New("endpoint has an unknown signature scheme")
	ErrEmptySecret         = errors.New("endpoint has no verification secret")
	ErrTenantUnresolved    = errors.New("no registered routing key resolves this record to a tenant")
	ErrTenantContradiction = errors.New("payload asserts a tenant that contradicts the connection binding")
	ErrRoutingValueMissing = errors.New("record carries no value for the connection's routing attribute")
)

// Endpoint is the verification configuration for one inbound endpoint.
type Endpoint struct {
	EndpointID   string
	ConnectionID string
	// TenantID is the connection's binding. Authoritative under
	// ModeDedicatedTenant; the owning partner scope under ModeSharedPartner.
	TenantID         string
	ProviderName     string
	Scheme           SignatureScheme
	SignatureHeader  string
	ToleranceSeconds int
	Mode             ConnectionMode
	// RoutingAttribute names the trusted field a shared connection resolves on,
	// e.g. "merchant_account" or "operator_code". Ignored when dedicated.
	RoutingAttribute string
}

// Tolerance returns the endpoint's replay window, defaulting to INT-WHK-004.
func (e Endpoint) Tolerance() time.Duration {
	if e.ToleranceSeconds <= 0 {
		return DefaultTolerance
	}
	return time.Duration(e.ToleranceSeconds) * time.Second
}

// Verify checks a signature header against the raw request bytes.
//
// body must be the bytes exactly as received. Re-marshalling a decoded payload
// and signing that instead is the classic way to make a correct implementation
// reject correct traffic, so the caller reads the body once and passes it here
// untouched.
func Verify(e Endpoint, secret string, body []byte, header string, now time.Time) error {
	if strings.TrimSpace(secret) == "" {
		return ErrEmptySecret
	}
	if strings.TrimSpace(header) == "" {
		return ErrNoSignature
	}

	switch e.Scheme {
	case SchemeStripeV1, SchemeZoikoNexHMACV1:
		return verifyTimestampedHMAC(secret, body, header, e.Tolerance(), now)
	default:
		return fmt.Errorf("%w: %q", ErrUnknownScheme, e.Scheme)
	}
}

// verifyTimestampedHMAC handles both schemes: they share the wire format
// "t=<unix>,v1=<hex>" over "<t>.<body>", differing only in that Stripe may send
// several v1 values during a rotation.
func verifyTimestampedHMAC(secret string, body []byte, header string, tolerance time.Duration, now time.Time) error {
	var (
		timestamp  string
		candidates []string
	)
	for _, part := range strings.Split(header, ",") {
		key, value, found := strings.Cut(strings.TrimSpace(part), "=")
		if !found {
			continue
		}
		switch key {
		case "t":
			timestamp = value
		case "v1":
			candidates = append(candidates, value)
		}
	}
	if timestamp == "" || len(candidates) == 0 {
		return ErrSignatureMalformed
	}

	seconds, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return ErrSignatureMalformed
	}

	// INT-WHK-004. Checked in both directions: a timestamp far in the future is
	// as much a sign of a forged header as one far in the past.
	drift := now.Sub(time.Unix(seconds, 0))
	if drift < 0 {
		drift = -drift
	}
	if drift > tolerance {
		return ErrSignatureStale
	}

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp))
	mac.Write([]byte("."))
	mac.Write(body)
	expected := hex.EncodeToString(mac.Sum(nil))

	// Every candidate is compared, and always in constant time, so the number of
	// comparisons performed does not depend on which one matched.
	matched := false
	for _, candidate := range candidates {
		if hmac.Equal([]byte(expected), []byte(strings.TrimSpace(candidate))) {
			matched = true
		}
	}
	if !matched {
		return ErrSignatureMismatch
	}
	return nil
}

// TenantRoute is one registered routing key for a shared connection.
type TenantRoute struct {
	RoutingAttribute string
	RoutingValue     string
	TenantID         string
}

// ResolveTenant decides which tenant a verified record belongs to.
//
// INT-TEN-001: the payload's own tenant claim is never sufficient on its own.
// What the payload may supply is the VALUE of the connection's registered
// routing attribute — a merchant account, a subaccount, an operator code. Which
// tenant that value means is decided by the routes table.
//
// claimedTenantID is whatever the payload asserted, or empty. It is used only to
// contradict: if it disagrees with what the server resolved, the record is
// rejected rather than quietly accepted under the resolved tenant (INT-TEN-002).
// It can never widen access.
func ResolveTenant(e Endpoint, routingValue, claimedTenantID string, routes []TenantRoute) (string, error) {
	switch e.Mode {
	case ModeSharedPartner:
		if strings.TrimSpace(e.RoutingAttribute) == "" {
			// A shared connection with no registered resolver has no safe answer.
			// INT-TEN-004: no default tenant, no best guess.
			return "", ErrTenantUnresolved
		}
		if strings.TrimSpace(routingValue) == "" {
			return "", ErrRoutingValueMissing
		}
		resolved := ""
		for _, route := range routes {
			if route.RoutingAttribute != e.RoutingAttribute {
				continue
			}
			if route.RoutingValue != routingValue {
				continue
			}
			if resolved != "" && resolved != route.TenantID {
				// Defence in depth: the unique index on
				// (connection_id, routing_attribute, routing_value) makes this
				// unreachable, but an ambiguous resolution must never fall through
				// to a first-match-wins answer.
				return "", ErrTenantUnresolved
			}
			resolved = route.TenantID
		}
		if resolved == "" {
			return "", ErrTenantUnresolved
		}
		if claimedTenantID != "" && claimedTenantID != resolved {
			return "", ErrTenantContradiction
		}
		return resolved, nil

	default:
		// INT-TEN-002: the connection binding is the answer. A payload claiming a
		// different tenant is a contradiction, not an override.
		if e.TenantID == "" {
			return "", ErrTenantUnresolved
		}
		if claimedTenantID != "" && claimedTenantID != e.TenantID {
			return "", ErrTenantContradiction
		}
		return e.TenantID, nil
	}
}

// IsSecuritySignal reports whether a rejection is a security event rather than
// an ordinary processing failure. INT-WHK-003 and INT-REL-004: these quarantine
// and are not replayable from a DLQ.
func IsSecuritySignal(err error) bool {
	switch {
	case errors.Is(err, ErrNoSignature),
		errors.Is(err, ErrSignatureMalformed),
		errors.Is(err, ErrSignatureStale),
		errors.Is(err, ErrSignatureMismatch),
		errors.Is(err, ErrUnknownScheme),
		errors.Is(err, ErrEmptySecret):
		return true
	default:
		return false
	}
}

// IsTenancySignal reports whether a rejection is a tenant-resolution failure.
// INT-TEN-004: quarantine, never a default tenant.
func IsTenancySignal(err error) bool {
	switch {
	case errors.Is(err, ErrTenantUnresolved),
		errors.Is(err, ErrTenantContradiction),
		errors.Is(err, ErrRoutingValueMissing):
		return true
	default:
		return false
	}
}

// ─── Persistence contracts ───────────────────────────────────────────────────
//
// These live in the domain package so the use case and the repository agree on
// one definition. Declaring a matching pair either side of the boundary would
// compile, but errors.Is would silently stop matching across two sentinels that
// merely read alike — and the one place that matters is the duplicate check,
// where a missed match turns a provider's ordinary retry into a 503.

// ErrEndpointNotFound means no active endpoint is accepting traffic for the
// connection: unknown, disabled, or on a connection under INT-ARC-003
// disablement. The three are deliberately indistinguishable to a caller.
var ErrEndpointNotFound = errors.New("no active inbound endpoint for this connection")

// ErrDuplicateEvent means the provider event was already received on this
// connection (INT-WHK-005).
var ErrDuplicateEvent = errors.New("provider event already received on this connection")

// ReceivedEvent is a verified inbound webhook awaiting publication.
type ReceivedEvent struct {
	InboundEventID    string
	EndpointID        string
	ConnectionID      string
	TenantID          string
	ProviderName      string
	ProviderEventID   string
	ProviderEventType string
	Payload           []byte
	CorrelationID     string
	ReceivedAt        time.Time
}

// QuarantineEntry is a record refused before business processing
// (INT-REL-004). TenantID is empty when resolution is what failed: INT-TEN-004
// has no default tenant, so an unresolvable record is recorded without one.
type QuarantineEntry struct {
	TenantID      string
	ConnectionID  string
	SourceType    string
	ReasonCode    string
	Description   string
	PayloadRef    string
	Headers       map[string]string
	CorrelationID string
}
