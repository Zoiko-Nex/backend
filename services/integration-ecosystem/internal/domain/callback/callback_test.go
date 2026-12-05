package callback

// Unit tests for the rules that decide whether a notification is believed
// (X05 — callback forgery) and whether it is a redelivery (X04 — duplicate
// callbacks). Until these existed the rules were exercised only by the
// database tests, which CI skips without INTEGRATION_TEST_DSN.

import (
	"errors"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func endpointWith(token string, enforce bool, cidrs ...string) Endpoint {
	e := Endpoint{EnforceSourceAllowlist: enforce, AllowedSourceCIDRs: cidrs}
	e.WithTokenHash(HashToken(token))
	return e
}

var mvnoc = netip.MustParseAddr("203.0.113.10") // documentation range

func TestAuthenticateRefusesAWrongToken(t *testing.T) {
	e := endpointWith("right", true, "203.0.113.0/24")
	for _, tok := range []string{"", "wrong", "right ", "RIGHT", HashToken("right")} {
		if err := e.Authenticate(tok, mvnoc); !errors.Is(err, ErrBadToken) {
			t.Errorf("token %q: got %v, want ErrBadToken", tok, err)
		}
	}
}

// Presenting the stored hash instead of the token must not work: the database
// holds hashes, so a leaked row would otherwise be a working credential.
func TestAuthenticateDoesNotAcceptTheStoredHash(t *testing.T) {
	e := endpointWith("right", false)
	if err := e.Authenticate(e.TokenHash(), mvnoc); !errors.Is(err, ErrBadToken) {
		t.Fatalf("the stored hash authenticated: %v", err)
	}
}

func TestAuthenticateChecksTheSourceAfterTheToken(t *testing.T) {
	e := endpointWith("right", true, "203.0.113.0/24")
	if err := e.Authenticate("right", mvnoc); err != nil {
		t.Fatalf("allowed source refused: %v", err)
	}
	if err := e.Authenticate("right", netip.MustParseAddr("198.51.100.7")); !errors.Is(err, ErrSourceNotAllowed) {
		t.Fatalf("source outside the allowlist: got %v", err)
	}
	// A wrong token is reported as such even from a foreign address, so the
	// answer never confirms which addresses are allowed.
	if err := e.Authenticate("wrong", netip.MustParseAddr("198.51.100.7")); !errors.Is(err, ErrBadToken) {
		t.Fatalf("wrong token from a foreign source: got %v", err)
	}
}

// A new endpoint enforces an empty allowlist: every source is refused until
// MVNOC's addresses are listed (open item 13).
func TestAnEmptyEnforcedAllowlistRefusesEverySource(t *testing.T) {
	e := endpointWith("right", DefaultSettings().EnforceSourceAllowlist)
	if err := e.Authenticate("right", mvnoc); !errors.Is(err, ErrSourceNotAllowed) {
		t.Fatalf("a default endpoint accepted a source: %v", err)
	}
}

func TestAllowlistOffAcceptsAnySourceWithTheToken(t *testing.T) {
	e := endpointWith("right", false)
	if err := e.Authenticate("right", netip.MustParseAddr("198.51.100.7")); err != nil {
		t.Fatalf("allowlist off still refused: %v", err)
	}
}

// Go's listener reports an IPv4 client on a dual-stack socket as ::ffff:a.b.c.d.
// That must match an IPv4 CIDR, or MVNOC is refused in production while every
// IPv4-only test passes.
func TestIPv4MappedSourceMatchesAnIPv4Allowlist(t *testing.T) {
	e := endpointWith("right", true, "203.0.113.0/24")
	if err := e.Authenticate("right", netip.MustParseAddr("::ffff:203.0.113.10")); err != nil {
		t.Fatalf("IPv4-mapped source refused: %v", err)
	}
}

func TestAnUnparseableStoredCIDRMatchesNothing(t *testing.T) {
	e := endpointWith("right", true, "not-a-cidr")
	if err := e.Authenticate("right", mvnoc); !errors.Is(err, ErrSourceNotAllowed) {
		t.Fatalf("a malformed stored CIDR matched: %v", err)
	}
}

func TestNewTokenIsRandomAndHashesToItsHash(t *testing.T) {
	a, ha, err := NewToken()
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := NewToken()
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Fatal("two tokens were equal")
	}
	if len(a) < 43 { // 32 bytes, base64url without padding
		t.Fatalf("token too short: %d chars", len(a))
	}
	if HashToken(a) != ha {
		t.Fatal("the returned hash is not the token's hash")
	}
	if strings.Contains(ha, a) {
		t.Fatal("the hash contains the token")
	}
}

// ── X04: what counts as a redelivery ────────────────────────────────────────

func TestDedupForAnAnswerToOurRequestIsForever(t *testing.T) {
	for name, r := range map[string]*Received{
		"transaction id": {ProviderTransactionID: "ZNTXN1"},
		"batch id":       {BatchID: "B1"},
	} {
		if d := DedupFor(r, false, time.Minute); d.Never || d.Within != 0 {
			t.Errorf("%s: %+v, want an unbounded dedup", name, d)
		}
	}
}

func TestDedupForAnUnsolicitedNotificationIsWindowed(t *testing.T) {
	d := DedupFor(&Received{RequestType: "RoamingNotification"}, false, 15*time.Minute)
	if d.Never || d.Within != 15*time.Minute {
		t.Fatalf("got %+v, want the endpoint's window", d)
	}
}

// Every port-out validation was asked and must be answered and recorded,
// even when a carrier asks the same question twice.
func TestDedupForASynchronousRequestIsNever(t *testing.T) {
	d := DedupFor(&Received{ProviderTransactionID: "ZNTXN1"}, true, time.Minute)
	if !d.Never {
		t.Fatalf("got %+v, want Never", d)
	}
}

func TestDigestIsStableAndBodySensitive(t *testing.T) {
	a := []byte(`{"requestType":"ActivateSubscriber"}`)
	if Digest(a) != Digest(append([]byte(nil), a...)) {
		t.Fatal("identical bodies digest differently")
	}
	if Digest(a) == Digest([]byte(`{"requestType":"ActivateSubscriber" }`)) {
		t.Fatal("different bodies digest the same")
	}
}

// ── Settings: the port-out fallback can never release a number ─────────────

func listed(code string) bool { return code == "6H" || code == "7A" || code == "8A" }

func TestSettingsRefuseApprovalAsTheFallback(t *testing.T) {
	for _, code := range []string{"7A", "7a", " 7A ", "\t7a\n"} {
		s := DefaultSettings()
		s.PortOutUnavailableCode = code
		if err := s.Validate(listed); !errors.Is(err, ErrNeverApprove) {
			t.Errorf("%q: got %v, want ErrNeverApprove", code, err)
		}
	}
}

func TestSettingsRefuseAnUnlistedFallback(t *testing.T) {
	s := DefaultSettings()
	s.PortOutUnavailableCode = "ZZ"
	if err := s.Validate(listed); !errors.Is(err, ErrUnknownPortOutCode) {
		t.Fatalf("got %v", err)
	}
	s = DefaultSettings()
	if err := s.Validate(nil); !errors.Is(err, ErrUnknownPortOutCode) {
		t.Fatalf("no code list must refuse, got %v", err)
	}
}

func TestSettingsBoundTheRedeliveryWindow(t *testing.T) {
	for _, w := range []time.Duration{0, 999 * time.Millisecond, 7*24*time.Hour + time.Second} {
		s := DefaultSettings()
		s.RedeliveryWindow = w
		if err := s.Validate(listed); !errors.Is(err, ErrRedeliveryWindow) {
			t.Errorf("window %v: got %v", w, err)
		}
	}
	for _, w := range []time.Duration{time.Second, 7 * 24 * time.Hour} {
		s := DefaultSettings()
		s.RedeliveryWindow = w
		if err := s.Validate(listed); err != nil {
			t.Errorf("window %v refused: %v", w, err)
		}
	}
}

func TestSettingsNormaliseTheAllowlist(t *testing.T) {
	s := DefaultSettings()
	s.AllowedSourceCIDRs = []string{" 203.0.113.10 ", "", "198.51.100.77/24", "2001:db8::1"}
	if err := s.Validate(listed); err != nil {
		t.Fatal(err)
	}
	want := []string{"203.0.113.10/32", "198.51.100.0/24", "2001:db8::1/128"}
	if strings.Join(s.AllowedSourceCIDRs, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v, want %v", s.AllowedSourceCIDRs, want)
	}
	s.AllowedSourceCIDRs = []string{"203.0.113.0/33"}
	if err := s.Validate(listed); !errors.Is(err, ErrInvalidCIDR) {
		t.Fatalf("invalid CIDR: got %v", err)
	}
}

func TestDefaultSettingsAreValid(t *testing.T) {
	s := DefaultSettings()
	if err := s.Validate(listed); err != nil {
		t.Fatalf("the defaults do not validate: %v", err)
	}
	if s.PortOutUnavailableCode == PortOutApproved {
		t.Fatal("the default fallback approves")
	}
}

func TestPatchKeepsFieldsItDoesNotSend(t *testing.T) {
	base := Settings{AllowedSourceCIDRs: []string{"203.0.113.0/24"}, EnforceSourceAllowlist: true,
		PortOutUnavailableCode: "6H", RedeliveryWindow: time.Hour}
	code := "8A"
	got := SettingsPatch{PortOutUnavailableCode: &code}.Apply(base)
	if got.PortOutUnavailableCode != "8A" || !got.EnforceSourceAllowlist ||
		len(got.AllowedSourceCIDRs) != 1 || got.RedeliveryWindow != time.Hour {
		t.Fatalf("a partial patch reset other fields: %+v", got)
	}
}
