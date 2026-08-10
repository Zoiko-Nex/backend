package webhook

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestSignAndVerify_RoundTrip(t *testing.T) {
	secret := "whsec_test"
	body := []byte(`{"event_id":"evt_1","event_type":"billing.invoice.generated.v1"}`)
	now := time.Unix(1_700_000_000, 0).UTC()

	sig, err := Sign(secret, body, now)
	if err != nil {
		t.Fatalf("Sign returned error: %v", err)
	}
	if !strings.HasPrefix(sig, "t=1700000000,v1=") {
		t.Fatalf("unexpected signature format: %s", sig)
	}
	if err := Verify(secret, body, sig, now, DefaultSignatureTolerance); err != nil {
		t.Fatalf("Verify rejected a signature it just produced: %v", err)
	}
}

// The timestamp must be inside the signed material — otherwise anyone who
// captured one delivery could replay it forever.
func TestVerify_RejectsStaleTimestamp(t *testing.T) {
	secret := "whsec_test"
	body := []byte(`{"a":1}`)
	signedAt := time.Unix(1_700_000_000, 0).UTC()

	sig, err := Sign(secret, body, signedAt)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}

	// Same signature, presented an hour later.
	err = Verify(secret, body, sig, signedAt.Add(time.Hour), DefaultSignatureTolerance)
	if !errors.Is(err, ErrSignatureStale) {
		t.Fatalf("expected ErrSignatureStale, got %v", err)
	}
}

func TestVerify_RejectsTamperedBodyAndWrongSecret(t *testing.T) {
	secret := "whsec_test"
	body := []byte(`{"amount":"10.00"}`)
	now := time.Unix(1_700_000_000, 0).UTC()
	sig, _ := Sign(secret, body, now)

	if err := Verify(secret, []byte(`{"amount":"10000.00"}`), sig, now, DefaultSignatureTolerance); !errors.Is(err, ErrSignatureMismatch) {
		t.Errorf("tampered body: expected ErrSignatureMismatch, got %v", err)
	}
	if err := Verify("whsec_other", body, sig, now, DefaultSignatureTolerance); !errors.Is(err, ErrSignatureMismatch) {
		t.Errorf("wrong secret: expected ErrSignatureMismatch, got %v", err)
	}
	if err := Verify(secret, body, "garbage", now, DefaultSignatureTolerance); !errors.Is(err, ErrSignatureMalformed) {
		t.Errorf("malformed header: expected ErrSignatureMalformed, got %v", err)
	}
}

func TestValidateCallbackURL(t *testing.T) {
	cases := []struct {
		name          string
		url           string
		allowInsecure bool
		wantErr       error
	}{
		{"https accepted", "https://tenant.example.com/hooks", false, nil},
		{"http rejected by default", "http://tenant.example.com/hooks", false, ErrCallbackNotHTTPS},
		{"http allowed in dev", "http://localhost:4000/hooks", true, nil},
		{"empty rejected", "", false, ErrCallbackRequired},
		{"relative rejected", "/hooks", false, ErrCallbackNotAbsolute},
		{"embedded credentials rejected", "https://user:pass@tenant.example.com/h", false, ErrCallbackUserinfo},
		{"non-http scheme rejected", "ftp://tenant.example.com/h", false, ErrCallbackNotHTTPS},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateCallbackURL(tc.url, tc.allowInsecure)
			if tc.wantErr == nil && err != nil {
				t.Fatalf("expected success, got %v", err)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("expected %v, got %v", tc.wantErr, err)
			}
		})
	}
}

func TestWantsEvent(t *testing.T) {
	cases := []struct {
		name       string
		status     string
		eventTypes []string
		eventType  string
		want       bool
	}{
		{"empty filter matches everything", StatusActive, nil, "billing.invoice.generated.v1", true},
		{"exact match", StatusActive, []string{"payment.capture.succeeded.v1"}, "payment.capture.succeeded.v1", true},
		{"non-match", StatusActive, []string{"payment.capture.succeeded.v1"}, "billing.invoice.generated.v1", false},
		{"prefix wildcard", StatusActive, []string{"billing.*"}, "billing.invoice.generated.v1", true},
		{"wildcard does not over-match", StatusActive, []string{"billing.*"}, "payment.capture.succeeded.v1", false},
		{"paused subscription never matches", StatusPaused, nil, "billing.invoice.generated.v1", false},
		{"disabled subscription never matches", StatusDisabled, []string{"*"}, "anything", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &Subscription{Status: tc.status, EventTypes: tc.eventTypes}
			if got := s.WantsEvent(tc.eventType); got != tc.want {
				t.Fatalf("WantsEvent(%q) = %v, want %v", tc.eventType, got, tc.want)
			}
		})
	}
}

func TestRecordFailure_BackoffThenDeadLetter(t *testing.T) {
	d := NewDelivery("sub", "tenant", "us-east-1", "evt_1", "billing.invoice.generated.v1", "{}", "")
	d.MaxAttempts = 3

	if dead := d.RecordFailure(500, "boom"); dead {
		t.Fatal("dead-lettered on the first failure")
	}
	if d.Status != DeliveryFailed {
		t.Fatalf("expected FAILED after attempt 1, got %s", d.Status)
	}
	if !d.NextAttemptAt.After(time.Now().UTC()) {
		t.Fatal("next attempt was not scheduled into the future")
	}

	if dead := d.RecordFailure(500, "boom"); dead {
		t.Fatal("dead-lettered on the second failure")
	}

	if dead := d.RecordFailure(500, "boom"); !dead {
		t.Fatal("expected dead-letter once max attempts were reached")
	}
	if d.Status != DeliveryDeadLettered {
		t.Fatalf("expected DEAD_LETTERED, got %s", d.Status)
	}
	if d.Attempts != 3 {
		t.Fatalf("expected 3 attempts, got %d", d.Attempts)
	}
}

func TestBackoffFor_IsMonotonicAndBounded(t *testing.T) {
	prev := time.Duration(0)
	for attempts := 1; attempts <= 10; attempts++ {
		d := BackoffFor(attempts)
		if d < prev {
			t.Fatalf("backoff decreased at attempt %d: %v after %v", attempts, d, prev)
		}
		if d > 30*time.Minute {
			t.Fatalf("backoff exceeded the cap at attempt %d: %v", attempts, d)
		}
		prev = d
	}
	// Past the schedule it must hold, not grow without bound.
	if BackoffFor(50) != BackoffFor(6) {
		t.Fatal("backoff kept growing past the end of the schedule")
	}
}

// A 4xx means the receiver understood us and objected: retrying an identical
// request wastes the attempt budget. 408/425/429 are the temporal exceptions.
func TestIsRetryableStatus(t *testing.T) {
	retryable := []int{408, 425, 429, 500, 502, 503, 504}
	notRetryable := []int{200, 201, 204, 400, 401, 403, 404, 409, 410, 422}

	for _, s := range retryable {
		if !IsRetryableStatus(s) {
			t.Errorf("status %d should be retryable", s)
		}
	}
	for _, s := range notRetryable {
		if IsRetryableStatus(s) {
			t.Errorf("status %d should not be retryable", s)
		}
	}
}

func TestNewSecret_IsUniqueAndHashed(t *testing.T) {
	s1, h1, err := NewSecret()
	if err != nil {
		t.Fatalf("NewSecret: %v", err)
	}
	s2, h2, _ := NewSecret()

	if s1 == s2 || h1 == h2 {
		t.Fatal("NewSecret produced identical output twice")
	}
	if !strings.HasPrefix(s1, "whsec_") {
		t.Errorf("secret missing whsec_ prefix: %s", s1)
	}
	if len(h1) != 64 {
		t.Errorf("expected a 64-char sha256 hex digest, got %d chars", len(h1))
	}
	if strings.Contains(h1, s1) {
		t.Error("hash contains the plaintext secret")
	}

	sub := &Subscription{SecretHash: h1}
	if !sub.MatchesSecret(s1) {
		t.Error("MatchesSecret rejected the correct secret")
	}
	if sub.MatchesSecret(s2) {
		t.Error("MatchesSecret accepted the wrong secret")
	}
}
