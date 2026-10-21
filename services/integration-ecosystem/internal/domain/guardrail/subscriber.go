// Package guardrail holds the checks applied to a provider call before it is
// dispatched, configured per connector as data (ZN-INT-IDD-001 §3, §9, §15):
//
//   - UAT confinement: before ACTIVE, a PRODUCTION_TEST_SUBSCRIBERS connector may
//     only change registered test subscribers;
//   - rate policies: the provider's own limits, enforced across replicas;
//   - brand authorizations: a sub-brand may provision through its parent brand's
//     connector only once the carrier has approved it.
package guardrail

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"unicode"
)

// IdentifierType names a subscriber identifier.
type IdentifierType string

const (
	IdentifierMSISDN IdentifierType = "MSISDN"
	IdentifierICCID  IdentifierType = "ICCID"
)

// identifierTypes is every identifier a test subscriber can be registered by,
// in display order.
var identifierTypes = []IdentifierType{IdentifierMSISDN, IdentifierICCID}

// IdentifierTypes lists the identifier types Key accepts (GET
// /v1/connector-vocabulary serves it to the console).
func IdentifierTypes() []string {
	out := make([]string, len(identifierTypes))
	for i, t := range identifierTypes {
		out[i] = string(t)
	}
	return out
}

// SubscriberRef is a subscriber identifier as it appears in a request.
type SubscriberRef struct {
	Type  IdentifierType
	Value string
}

// SubscriberKey is a subscriber identifier in the form the platform stores:
// an HMAC for matching and the last four digits for display. The raw value is
// never persisted — the space of US phone numbers is small enough that a plain
// hash would be reversed by enumeration.
type SubscriberKey struct {
	Type  IdentifierType
	HMAC  string
	Last4 string
}

// MinHashKeyBytes is the shortest acceptable HMAC key.
const MinHashKeyBytes = 32

var (
	ErrHashKeyTooShort  = errors.New("subscriber hash key must be at least 32 bytes")
	ErrNoHasher         = errors.New("subscriber hashing is not configured (SUBSCRIBER_HASH_KEY), so subscriber-scoped guardrails cannot be checked")
	ErrInvalidReference = errors.New("a subscriber identifier must be an MSISDN or ICCID of digits")
)

// Hasher turns identifiers into SubscriberKeys.
type Hasher struct{ key []byte }

// NewHasher builds a hasher. The key is a service secret.
func NewHasher(key []byte) (*Hasher, error) {
	if len(key) < MinHashKeyBytes {
		return nil, ErrHashKeyTooShort
	}
	return &Hasher{key: append([]byte(nil), key...)}, nil
}

// Key hashes one identifier. Formatting is normalised first, so "+1 (206)
// 555-0100" and "2065550100" are the same subscriber.
func (h *Hasher) Key(ref SubscriberRef) (SubscriberKey, error) {
	value := Normalize(ref.Type, ref.Value)
	if value == "" || !slices.Contains(identifierTypes, ref.Type) {
		return SubscriberKey{}, ErrInvalidReference
	}
	mac := hmac.New(sha256.New, h.key)
	mac.Write([]byte(string(ref.Type) + ":" + value))
	last4 := value
	if len(last4) > 4 {
		last4 = last4[len(last4)-4:]
	}
	return SubscriberKey{Type: ref.Type, HMAC: hex.EncodeToString(mac.Sum(nil)), Last4: last4}, nil
}

// Normalize keeps digits only. A US MSISDN given with its country code is
// reduced to the ten-digit form Nexus uses.
func Normalize(t IdentifierType, value string) string {
	var b strings.Builder
	for _, r := range value {
		if unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	digits := b.String()
	if t == IdentifierMSISDN && len(digits) == 11 && strings.HasPrefix(digits, "1") {
		digits = digits[1:]
	}
	return digits
}
