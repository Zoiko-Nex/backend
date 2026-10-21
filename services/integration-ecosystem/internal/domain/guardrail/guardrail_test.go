package guardrail

import (
	"errors"
	"strings"
	"testing"
)

var testKey = []byte("0123456789abcdef0123456789abcdef")

func TestHasherNormalisesAndNeverStoresTheNumber(t *testing.T) {
	h, err := NewHasher(testKey)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := h.Key(SubscriberRef{IdentifierMSISDN, "+1 (206) 555-0100"})
	b, _ := h.Key(SubscriberRef{IdentifierMSISDN, "2065550100"})
	if a.HMAC != b.HMAC {
		t.Fatal("the same number in two formats must be the same subscriber")
	}
	if a.Last4 != "0100" {
		t.Fatalf("last4 = %q", a.Last4)
	}
	if strings.Contains(a.HMAC, "2065550100") {
		t.Fatal("the stored key contains the number")
	}

	iccid, _ := h.Key(SubscriberRef{IdentifierICCID, "2065550100"})
	if iccid.HMAC == a.HMAC {
		t.Fatal("an ICCID and an MSISDN with the same digits must not collide")
	}

	other, _ := NewHasher([]byte("ffffffffffffffffffffffffffffffff"))
	c, _ := other.Key(SubscriberRef{IdentifierMSISDN, "2065550100"})
	if c.HMAC == a.HMAC {
		t.Fatal("the key must depend on the service secret, or it can be enumerated")
	}
}

func TestHasherRefusesWeakKeysAndBadInput(t *testing.T) {
	if _, err := NewHasher([]byte("short")); !errors.Is(err, ErrHashKeyTooShort) {
		t.Fatalf("got %v", err)
	}
	h, _ := NewHasher(testKey)
	for _, ref := range []SubscriberRef{{IdentifierMSISDN, ""}, {IdentifierMSISDN, "abc"}, {"IMEI", "123"}} {
		if _, err := h.Key(ref); !errors.Is(err, ErrInvalidReference) {
			t.Errorf("%+v: got %v", ref, err)
		}
	}
}

func TestRatePolicyValidationAndMatching(t *testing.T) {
	// MVNOC's per-subscriber provisioning limit, as an operator would enter it.
	p := RatePolicy{
		PolicyName: " provisioning per subscriber ", Scope: "subscriber",
		AppliesTo: []string{" any_write "}, MaxRequests: 20, WindowSeconds: 3600,
		MinIntervalSeconds: 5, SourceReference: "MVNOC answer #4, 2026-10-21",
	}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	if p.Scope != ScopeSubscriber || p.AppliesTo[0] != AppliesAnyWrite {
		t.Fatalf("not normalised: %+v", p)
	}
	if !p.Applies("MUTATE_IRREVERSIBLE", true) || p.Applies("READ", false) {
		t.Fatal("ANY_WRITE must match writes only")
	}

	bulk := RatePolicy{PolicyName: "bulk", Scope: ScopeConnector, AppliesTo: []string{"BATCH_SUBMIT"},
		MaxRequests: 4, WindowSeconds: 1, SourceReference: "MVNOC answer #4"}
	if err := bulk.Validate(); err != nil {
		t.Fatal(err)
	}
	if !bulk.Applies("BATCH_SUBMIT", true) || bulk.Applies("MUTATE_REVERSIBLE", true) {
		t.Fatal("an effect-class policy must match only that class")
	}

	for name, mutate := range map[string]func(*RatePolicy){
		"no source":    func(p *RatePolicy) { p.SourceReference = "" },
		"zero limit":   func(p *RatePolicy) { p.MaxRequests = 0 },
		"bad scope":    func(p *RatePolicy) { p.Scope = "TENANT" },
		"applies none": func(p *RatePolicy) { p.AppliesTo = []string{" "} },
	} {
		q := bulk
		q.AppliesTo = append([]string(nil), bulk.AppliesTo...)
		mutate(&q)
		if err := q.Validate(); !errors.Is(err, ErrInvalidPolicy) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}
