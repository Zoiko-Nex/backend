package inboundwebhook

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"testing"
	"time"
)

const testSecret = "whsec_a_secret_long_enough_to_be_real"

func sign(secret string, ts time.Time, body []byte) string {
	t := strconv.FormatInt(ts.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(t))
	mac.Write([]byte("."))
	mac.Write(body)
	return "t=" + t + ",v1=" + hex.EncodeToString(mac.Sum(nil))
}

func stripeEndpoint() Endpoint {
	return Endpoint{
		EndpointID:       "ep-1",
		ConnectionID:     "conn-1",
		TenantID:         "tenant-a",
		ProviderName:     "stripe",
		Scheme:           SchemeStripeV1,
		SignatureHeader:  "Stripe-Signature",
		ToleranceSeconds: 300,
		Mode:             ModeDedicatedTenant,
	}
}

// ─── INT-WHK-002: verification against the raw bytes ─────────────────────────

func TestVerifyAcceptsAValidSignature(t *testing.T) {
	body := []byte(`{"id":"evt_1","type":"payment_intent.succeeded"}`)
	now := time.Now()

	if err := Verify(stripeEndpoint(), testSecret, body, sign(testSecret, now, body), now); err != nil {
		t.Fatalf("a correctly signed webhook was rejected: %v", err)
	}
}

func TestVerifyRejectsATamperedBody(t *testing.T) {
	body := []byte(`{"id":"evt_1","amount":100}`)
	now := time.Now()
	header := sign(testSecret, now, body)

	tampered := []byte(`{"id":"evt_1","amount":900000}`)
	if err := Verify(stripeEndpoint(), testSecret, tampered, header, now); !errors.Is(err, ErrSignatureMismatch) {
		t.Fatalf("want ErrSignatureMismatch for a modified body, got %v", err)
	}
}

func TestVerifyRejectsTheWrongSecret(t *testing.T) {
	body := []byte(`{"id":"evt_1"}`)
	now := time.Now()
	header := sign("whsec_a_different_endpoints_secret", now, body)

	if err := Verify(stripeEndpoint(), testSecret, body, header, now); !errors.Is(err, ErrSignatureMismatch) {
		t.Fatalf("want ErrSignatureMismatch when another endpoint's secret signed it, got %v", err)
	}
}

// TestVerifyAcceptsAnyV1DuringRotation covers the case that makes a rotation
// survivable: Stripe sends every active secret's signature in one header.
func TestVerifyAcceptsAnyV1DuringRotation(t *testing.T) {
	body := []byte(`{"id":"evt_rotate"}`)
	now := time.Now()
	ts := strconv.FormatInt(now.Unix(), 10)

	mac := hmac.New(sha256.New, []byte(testSecret))
	mac.Write([]byte(ts + "."))
	mac.Write(body)
	good := hex.EncodeToString(mac.Sum(nil))

	header := fmt.Sprintf("t=%s,v1=%s,v1=%s", ts, "00deadbeef", good)
	if err := Verify(stripeEndpoint(), testSecret, body, header, now); err != nil {
		t.Fatalf("a header carrying the retired and current signatures was rejected: %v", err)
	}
}

func TestVerifyRejectsAMissingOrMalformedHeader(t *testing.T) {
	body := []byte(`{}`)
	now := time.Now()

	cases := []struct {
		name   string
		header string
		want   error
	}{
		{"absent", "", ErrNoSignature},
		{"whitespace only", "   ", ErrNoSignature},
		{"no timestamp", "v1=abcdef", ErrSignatureMalformed},
		{"no signature value", "t=" + strconv.FormatInt(now.Unix(), 10), ErrSignatureMalformed},
		{"unparseable timestamp", "t=not-a-number,v1=abcdef", ErrSignatureMalformed},
		{"unrelated header content", "sha256=abcdef", ErrSignatureMalformed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := Verify(stripeEndpoint(), testSecret, body, tc.header, now); !errors.Is(err, tc.want) {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
		})
	}
}

func TestVerifyRejectsAnEmptySecret(t *testing.T) {
	body := []byte(`{}`)
	now := time.Now()
	if err := Verify(stripeEndpoint(), "", body, sign(testSecret, now, body), now); !errors.Is(err, ErrEmptySecret) {
		t.Fatal("an endpoint with no secret verified a signature")
	}
}

func TestVerifyRejectsAnUnknownScheme(t *testing.T) {
	e := stripeEndpoint()
	e.Scheme = "SOME_PROVIDER_V2"
	body := []byte(`{}`)
	now := time.Now()
	if err := Verify(e, testSecret, body, sign(testSecret, now, body), now); !errors.Is(err, ErrUnknownScheme) {
		t.Fatal("an unconfigured scheme was accepted rather than refused")
	}
}

// ─── INT-WHK-004: the replay window ──────────────────────────────────────────

// TestVerifyRejectsAReplayOutsideTheWindow is the property the previous receiver
// had no way to enforce: it signed the body alone, with no timestamp, so a
// captured webhook stayed valid forever.
func TestVerifyRejectsAReplayOutsideTheWindow(t *testing.T) {
	body := []byte(`{"id":"evt_replay"}`)
	captured := time.Now()
	header := sign(testSecret, captured, body)

	replayed := captured.Add(6 * time.Minute)
	if err := Verify(stripeEndpoint(), testSecret, body, header, replayed); !errors.Is(err, ErrSignatureStale) {
		t.Fatalf("want ErrSignatureStale replaying a 6-minute-old webhook, got %v", err)
	}
}

func TestVerifyRejectsAFutureTimestamp(t *testing.T) {
	body := []byte(`{"id":"evt_future"}`)
	now := time.Now()
	header := sign(testSecret, now.Add(10*time.Minute), body)

	if err := Verify(stripeEndpoint(), testSecret, body, header, now); !errors.Is(err, ErrSignatureStale) {
		t.Fatalf("want ErrSignatureStale for a timestamp 10 minutes ahead, got %v", err)
	}
}

func TestToleranceWindowBoundaries(t *testing.T) {
	body := []byte(`{"id":"evt_edge"}`)
	now := time.Now()

	cases := []struct {
		name    string
		age     time.Duration
		wantErr bool
	}{
		{"well inside", 30 * time.Second, false},
		{"just inside", 4*time.Minute + 59*time.Second, false},
		{"just outside", 5*time.Minute + 1*time.Second, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			header := sign(testSecret, now.Add(-tc.age), body)
			err := Verify(stripeEndpoint(), testSecret, body, header, now)
			if tc.wantErr && !errors.Is(err, ErrSignatureStale) {
				t.Fatalf("want stale at age %s, got %v", tc.age, err)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("want accepted at age %s, got %v", tc.age, err)
			}
		})
	}
}

func TestEndpointToleranceOverridesTheDefault(t *testing.T) {
	e := stripeEndpoint()
	e.ToleranceSeconds = 60

	body := []byte(`{"id":"evt_tight"}`)
	now := time.Now()
	header := sign(testSecret, now.Add(-90*time.Second), body)

	if err := Verify(e, testSecret, body, header, now); !errors.Is(err, ErrSignatureStale) {
		t.Fatal("a provider contract requiring a tighter window was not honoured")
	}
}

func TestZeroToleranceFallsBackToTheStandardWindow(t *testing.T) {
	e := stripeEndpoint()
	e.ToleranceSeconds = 0

	if got := e.Tolerance(); got != DefaultTolerance {
		t.Fatalf("want the INT-WHK-004 default of %s, got %s", DefaultTolerance, got)
	}
}

// ─── INT-TEN-001..004: tenant resolution ─────────────────────────────────────

// TestDedicatedConnectionIgnoresThePayloadTenantClaim is the central regression
// test. The payments receiver read the tenant straight out of the body, so a
// single global secret let its holder assert any tenant it liked.
func TestDedicatedConnectionIgnoresThePayloadTenantClaim(t *testing.T) {
	e := stripeEndpoint() // bound to tenant-a

	got, err := ResolveTenant(e, "", "", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "tenant-a" {
		t.Fatalf("want the connection binding tenant-a, got %q", got)
	}
}

func TestDedicatedConnectionRejectsAContradictoryClaim(t *testing.T) {
	e := stripeEndpoint() // bound to tenant-a

	_, err := ResolveTenant(e, "", "tenant-b", nil)
	if !errors.Is(err, ErrTenantContradiction) {
		t.Fatalf("a payload claiming another tenant was not refused: %v", err)
	}
}

func TestSharedConnectionResolvesFromRegisteredRoutingKey(t *testing.T) {
	e := stripeEndpoint()
	e.Mode = ModeSharedPartner
	e.RoutingAttribute = "merchant_account"

	routes := []TenantRoute{
		{RoutingAttribute: "merchant_account", RoutingValue: "acct_111", TenantID: "tenant-a"},
		{RoutingAttribute: "merchant_account", RoutingValue: "acct_222", TenantID: "tenant-b"},
	}

	got, err := ResolveTenant(e, "acct_222", "", routes)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "tenant-b" {
		t.Fatalf("want tenant-b for acct_222, got %q", got)
	}
}

func TestSharedConnectionRejectsAnUnmappedRoutingValue(t *testing.T) {
	e := stripeEndpoint()
	e.Mode = ModeSharedPartner
	e.RoutingAttribute = "merchant_account"

	routes := []TenantRoute{
		{RoutingAttribute: "merchant_account", RoutingValue: "acct_111", TenantID: "tenant-a"},
	}

	// INT-TEN-004: no default tenant, no best-guess routing.
	if _, err := ResolveTenant(e, "acct_999", "", routes); !errors.Is(err, ErrTenantUnresolved) {
		t.Fatalf("an unmapped merchant account resolved to something: %v", err)
	}
}

func TestSharedConnectionRejectsAPayloadTenantWithNoRoutingValue(t *testing.T) {
	e := stripeEndpoint()
	e.Mode = ModeSharedPartner
	e.RoutingAttribute = "merchant_account"

	routes := []TenantRoute{
		{RoutingAttribute: "merchant_account", RoutingValue: "acct_111", TenantID: "tenant-a"},
	}

	// The payload names a real tenant and nothing else. That is exactly the
	// free-form claim INT-TEN-003 says is insufficient.
	if _, err := ResolveTenant(e, "", "tenant-a", routes); !errors.Is(err, ErrRoutingValueMissing) {
		t.Fatalf("a bare payload tenant claim was accepted on a shared connection: %v", err)
	}
}

func TestSharedConnectionRejectsAContradictoryClaim(t *testing.T) {
	e := stripeEndpoint()
	e.Mode = ModeSharedPartner
	e.RoutingAttribute = "merchant_account"

	routes := []TenantRoute{
		{RoutingAttribute: "merchant_account", RoutingValue: "acct_111", TenantID: "tenant-a"},
	}

	if _, err := ResolveTenant(e, "acct_111", "tenant-b", routes); !errors.Is(err, ErrTenantContradiction) {
		t.Fatal("a routing key resolving to tenant-a accepted a payload claiming tenant-b")
	}
}

func TestSharedConnectionWithNoResolverConfiguredResolvesNothing(t *testing.T) {
	e := stripeEndpoint()
	e.Mode = ModeSharedPartner
	e.RoutingAttribute = "" // never registered

	// It must not quietly fall back to the connection's own tenant binding.
	if _, err := ResolveTenant(e, "acct_111", "", nil); !errors.Is(err, ErrTenantUnresolved) {
		t.Fatalf("a shared connection with no resolver fell back to a tenant: %v", err)
	}
}

func TestRoutingKeyForAnotherAttributeDoesNotResolve(t *testing.T) {
	e := stripeEndpoint()
	e.Mode = ModeSharedPartner
	e.RoutingAttribute = "merchant_account"

	// A route registered under a different attribute must not match on value
	// alone, or one connection's operator code could select another's tenant.
	routes := []TenantRoute{
		{RoutingAttribute: "operator_code", RoutingValue: "acct_111", TenantID: "tenant-z"},
	}

	if _, err := ResolveTenant(e, "acct_111", "", routes); !errors.Is(err, ErrTenantUnresolved) {
		t.Fatal("a routing key for a different attribute matched on value alone")
	}
}

// ─── INT-WHK-003 / INT-REL-004: rejection classification ─────────────────────

func TestRejectionsAreClassifiedForQuarantine(t *testing.T) {
	security := []error{
		ErrNoSignature, ErrSignatureMalformed, ErrSignatureStale,
		ErrSignatureMismatch, ErrUnknownScheme, ErrEmptySecret,
	}
	for _, err := range security {
		if !IsSecuritySignal(err) {
			t.Errorf("%v is not classified as a security signal, so it would be replayable from a DLQ", err)
		}
		if IsTenancySignal(err) {
			t.Errorf("%v is classified as both a security and a tenancy signal", err)
		}
	}

	tenancy := []error{ErrTenantUnresolved, ErrTenantContradiction, ErrRoutingValueMissing}
	for _, err := range tenancy {
		if !IsTenancySignal(err) {
			t.Errorf("%v is not classified as a tenancy signal", err)
		}
		if IsSecuritySignal(err) {
			t.Errorf("%v is classified as both a tenancy and a security signal", err)
		}
	}

	if IsSecuritySignal(errors.New("database unavailable")) {
		t.Error("an ordinary processing failure was classified as a security signal")
	}
}

// TestWrappedRejectionsStayClassified guards the classification against a caller
// that adds context to the error on its way up.
func TestWrappedRejectionsStayClassified(t *testing.T) {
	wrapped := fmt.Errorf("verifying endpoint ep-1: %w", ErrSignatureMismatch)
	if !IsSecuritySignal(wrapped) {
		t.Fatal("a wrapped signature failure lost its security classification")
	}
}
