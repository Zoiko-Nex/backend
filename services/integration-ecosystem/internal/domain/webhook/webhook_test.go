package webhook

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// ─── §9.2 authenticity and replay resistance ─────────────────────────────────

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

// The timestamp is inside the signed material precisely so a captured delivery
// cannot be replayed indefinitely (§9.2).
func TestVerify_RejectsStaleTimestamp(t *testing.T) {
	secret := "whsec_test"
	body := []byte(`{"a":1}`)
	signedAt := time.Unix(1_700_000_000, 0).UTC()

	sig, err := Sign(secret, body, signedAt)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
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

// §9.2: five minutes is the default consumer replay-tolerance window.
func TestDefaultSignatureTolerance_MatchesDirective(t *testing.T) {
	if DefaultSignatureTolerance != 5*time.Minute {
		t.Fatalf("ED-2026-08 §9.2 specifies a five-minute default, got %v", DefaultSignatureTolerance)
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

// ─── §8.1 recovery entitlement ───────────────────────────────────────────────

func newTestDelivery() *Delivery {
	return NewDelivery("sub", "tenant", "us-east-1", "evt_1",
		"billing.invoice.generated.v1", `{"event_id":"evt_1"}`, "", 1, 30)
}

// The entitlement is a 24-hour deadline, not an attempt budget.
func TestApplyOutcome_TransientSchedulesWithinWindow(t *testing.T) {
	d := newTestDelivery()
	now := time.Unix(1_700_000_000, 0).UTC()

	if terminal := d.ApplyOutcome(ClassifyStatus(503, 0), 503, "boom", now, 0); terminal {
		t.Fatal("a single 503 must not be terminal")
	}
	if d.Status != DeliveryFailed {
		t.Fatalf("expected FAILED, got %s", d.Status)
	}
	if d.FirstFailedAt == nil || d.DeadlineAt == nil {
		t.Fatal("the recovery window was not opened on first failure")
	}
	if got := d.DeadlineAt.Sub(*d.FirstFailedAt); got != RecoveryWindow {
		t.Fatalf("expected a %v window, got %v", RecoveryWindow, got)
	}
	if d.NextAttemptAt.Before(now) || !d.NextAttemptAt.Before(*d.DeadlineAt) {
		t.Fatalf("next attempt %v is not inside [now, deadline)", d.NextAttemptAt)
	}
	if d.OutcomeClass != OutcomeTransient {
		t.Errorf("outcome_class = %s, want TRANSIENT", d.OutcomeClass)
	}
}

// §8.1: "reaching a ceiling early must not shorten the 24-hour recovery
// entitlement: the delivery remains queued and receives a final deadline attempt."
func TestApplyOutcome_AttemptCeilingDoesNotShortenEntitlement(t *testing.T) {
	d := newTestDelivery()
	now := time.Unix(1_700_000_000, 0).UTC()
	first := now
	d.FirstFailedAt = &first
	deadline := Deadline(first)
	d.DeadlineAt = &deadline
	d.Attempts = AttemptCeiling - 1

	if terminal := d.ApplyOutcome(ClassifyStatus(503, 0), 503, "boom", now, 0); terminal {
		t.Fatal("hitting the attempt ceiling must not dead-letter early")
	}
	if !d.NextAttemptAt.Equal(deadline) {
		t.Fatalf("expected the delivery to wait for the deadline, next attempt = %v", d.NextAttemptAt)
	}
	if d.Status != DeliveryFailed {
		t.Fatalf("expected FAILED (still queued), got %s", d.Status)
	}
}

// Past the deadline exactly one final attempt is owed, then it dead-letters.
func TestApplyOutcome_FinalAttemptThenDeadLetter(t *testing.T) {
	d := newTestDelivery()
	base := time.Unix(1_700_000_000, 0).UTC()
	first := base
	d.FirstFailedAt = &first
	deadline := Deadline(first)
	d.DeadlineAt = &deadline
	past := deadline.Add(time.Minute)

	if terminal := d.ApplyOutcome(ClassifyStatus(503, 0), 503, "boom", past, 0); terminal {
		t.Fatal("the final deadline attempt was not granted")
	}
	if !d.FinalAttemptMade {
		t.Fatal("FinalAttemptMade was not recorded")
	}
	if terminal := d.ApplyOutcome(ClassifyStatus(503, 0), 503, "boom", past, 0); !terminal {
		t.Fatal("expected dead-letter after the final attempt failed")
	}
	if d.Status != DeliveryDeadLettered {
		t.Fatalf("expected DEAD_LETTERED, got %s", d.Status)
	}
}

// §8.3: a semantic 4xx is a refusal the receiver will repeat. Park immediately;
// do not hot-loop and do not spend the recovery window.
func TestApplyOutcome_ContractFailureParksImmediately(t *testing.T) {
	for _, status := range []int{400, 405, 413, 415, 422, 409} {
		d := newTestDelivery()
		now := time.Unix(1_700_000_000, 0).UTC()
		if terminal := d.ApplyOutcome(ClassifyStatus(status, 0), status, "nope", now, 0); !terminal {
			t.Errorf("status %d: expected a terminal park", status)
		}
		if d.Status != DeliveryParked {
			t.Errorf("status %d: expected PARKED, got %s", status, d.Status)
		}
		if d.OutcomeClass != OutcomeContract {
			t.Errorf("status %d: outcome_class = %s, want CONTRACT", status, d.OutcomeClass)
		}
		if d.Attempts != 1 {
			t.Errorf("status %d: expected exactly one attempt, got %d", status, d.Attempts)
		}
	}
}

// §8.3: suspend the endpoint after three consecutive 410s, not before.
func TestApplyOutcome_ThreeConsecutive410sSuspend(t *testing.T) {
	d := newTestDelivery()
	now := time.Unix(1_700_000_000, 0).UTC()

	for i := 1; i <= 2; i++ {
		class := ClassifyStatus(410, d.Consecutive410+1)
		if terminal := d.ApplyOutcome(class, 410, "gone", now, 0); terminal {
			t.Fatalf("410 number %d should not yet suspend", i)
		}
	}
	class := ClassifyStatus(410, d.Consecutive410+1)
	if class.Action != ActionSuspendEndpoint {
		t.Fatalf("expected suspension on the third 410, got action %s", class.Action)
	}
	if terminal := d.ApplyOutcome(class, 410, "gone", now, 0); !terminal {
		t.Fatal("third 410 should be terminal")
	}
	if d.Status != DeliverySuspended {
		t.Fatalf("expected SUSPENDED, got %s", d.Status)
	}
}

// An unrelated status resets the counter, so a brief 410 blip cannot retire an
// endpoint via two failures separated by successes.
func TestApplyOutcome_Consecutive410ResetsOnOtherStatus(t *testing.T) {
	d := newTestDelivery()
	now := time.Unix(1_700_000_000, 0).UTC()
	d.ApplyOutcome(ClassifyStatus(410, 1), 410, "gone", now, 0)
	if d.Consecutive410 != 1 {
		t.Fatalf("expected 1, got %d", d.Consecutive410)
	}
	d.ApplyOutcome(ClassifyStatus(503, 0), 503, "boom", now, 0)
	if d.Consecutive410 != 0 {
		t.Fatalf("expected the 410 counter to reset, got %d", d.Consecutive410)
	}
}

// §8.3: Retry-After only where the taxonomy permits, always capped by the deadline.
func TestApplyOutcome_RetryAfterHonouredAndCapped(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()

	class := ClassifyStatus(429, 0)
	if !class.HonorRetryAfter {
		t.Fatal("429 must honour Retry-After")
	}
	d := newTestDelivery()
	d.ApplyOutcome(class, 429, "slow down", now, 90*time.Second)
	if got := d.NextAttemptAt.Sub(now); got != 90*time.Second {
		t.Fatalf("expected the Retry-After delay to be used, got %v", got)
	}

	d2 := newTestDelivery()
	d2.ApplyOutcome(ClassifyStatus(429, 0), 429, "slow down", now, 48*time.Hour)
	if d2.DeadlineAt == nil || !d2.NextAttemptAt.Equal(*d2.DeadlineAt) {
		t.Fatalf("expected the delay to be capped at the deadline, got %v", d2.NextAttemptAt)
	}

	if ClassifyStatus(400, 0).HonorRetryAfter {
		t.Error("400 must not honour Retry-After")
	}
}

// §8.2: a deferred delivery must not consume an attempt or move the deadline.
func TestDefer_DoesNotConsumeEntitlement(t *testing.T) {
	d := newTestDelivery()
	now := time.Unix(1_700_000_000, 0).UTC()
	d.ApplyOutcome(ClassifyStatus(503, 0), 503, "boom", now, 0)

	attemptsBefore := d.Attempts
	deadlineBefore := *d.DeadlineAt

	d.Defer(now.Add(time.Minute), "breaker OPEN")

	if d.Attempts != attemptsBefore {
		t.Errorf("Defer consumed an attempt: %d → %d", attemptsBefore, d.Attempts)
	}
	if !d.DeadlineAt.Equal(deadlineBefore) {
		t.Error("Defer moved the recovery deadline")
	}
	if d.Status != DeliveryPending {
		t.Errorf("expected PENDING after Defer, got %s", d.Status)
	}
}

// §8.1 full jitter: uniform in (0, min(cap, 30s·2^(i-1))].
func TestNextDelay_FullJitterBounds(t *testing.T) {
	orig := jitterSource
	defer func() { jitterSource = orig }()

	jitterSource = func(maxNanos int64) int64 { return maxNanos }

	expected := []time.Duration{
		30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute,
		8 * time.Minute, 16 * time.Minute, 32 * time.Minute, 64 * time.Minute,
		2 * time.Hour, 2 * time.Hour, 2 * time.Hour,
	}
	for i, want := range expected {
		if got := NextDelay(i + 1); got != want {
			t.Errorf("NextDelay(%d) = %v, want %v", i+1, got, want)
		}
	}

	jitterSource = func(int64) int64 { return 0 }
	if got := NextDelay(3); got != 0 {
		t.Errorf("expected a zero-jitter delay of 0, got %v", got)
	}
}

func TestRetryConstants_MatchDirective(t *testing.T) {
	if RetryBase != 30*time.Second {
		t.Errorf("§8.1 base is 30 seconds, got %v", RetryBase)
	}
	if RetryCap != 2*time.Hour {
		t.Errorf("§8.1 cap is 2 hours, got %v", RetryCap)
	}
	if RecoveryWindow != 24*time.Hour {
		t.Errorf("§8.1 recovery window is 24 hours, got %v", RecoveryWindow)
	}
	if DefaultReplayRetentionDays != 30 {
		t.Errorf("§8.4 default replay retention is 30 days, got %d", DefaultReplayRetentionDays)
	}
}

// ─── §8.3 taxonomy ───────────────────────────────────────────────────────────

func TestClassifyStatus_Taxonomy(t *testing.T) {
	cases := []struct {
		status int
		class  string
		action Action
	}{
		{200, OutcomeSuccess, ActionSucceeded},
		{204, OutcomeSuccess, ActionSucceeded},
		{301, OutcomeConfiguration, ActionRetry},
		{401, OutcomeConfiguration, ActionRetrySparse},
		{403, OutcomeConfiguration, ActionRetrySparse},
		{404, OutcomeConfiguration, ActionRetry},
		{408, OutcomeTransient, ActionRetry},
		{425, OutcomeTransient, ActionRetry},
		{429, OutcomeTransient, ActionRetry},
		{409, OutcomeContract, ActionPark},
		{422, OutcomeContract, ActionPark},
		{500, OutcomeTransient, ActionRetry},
		{503, OutcomeTransient, ActionRetry},
	}
	for _, tc := range cases {
		got := ClassifyStatus(tc.status, 0)
		if got.OutcomeClass != tc.class || got.Action != tc.action {
			t.Errorf("status %d: got (%s, %s), want (%s, %s)",
				tc.status, got.OutcomeClass, got.Action, tc.class, tc.action)
		}
	}
	// A redirect must alert: it is how an SSRF escapes address validation.
	if !ClassifyStatus(302, 0).Alert {
		t.Error("3xx must raise an alert")
	}
	// Only 503 honours Retry-After among 5xx (§8.3).
	if !ClassifyStatus(503, 0).HonorRetryAfter {
		t.Error("503 must honour Retry-After")
	}
	if ClassifyStatus(500, 0).HonorRetryAfter {
		t.Error("500 must not honour Retry-After")
	}
}

func TestClassifyTransportError(t *testing.T) {
	if c := ClassifyTransportError(true, false, false, false); c.OutcomeClass != OutcomeSecurity || c.Action != ActionPark {
		t.Errorf("egress refusal: got (%s, %s), want (SECURITY, PARK)", c.OutcomeClass, c.Action)
	}
	// §8.3 forbids an insecure fallback, so a TLS failure waits for a config fix
	// rather than being abandoned.
	if c := ClassifyTransportError(false, true, false, false); c.OutcomeClass != OutcomeSecurity || c.Action != ActionRetry {
		t.Errorf("TLS failure: got (%s, %s), want (SECURITY, RETRY)", c.OutcomeClass, c.Action)
	}
	if c := ClassifyTransportError(false, false, true, false); c.OutcomeClass != OutcomeTransient {
		t.Errorf("timeout: got %s, want TRANSIENT", c.OutcomeClass)
	}
}

// ─── §8.4 retention and erasure ──────────────────────────────────────────────

func TestCanReplay_RefusesErasedPayload(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()

	if err := newTestDelivery().CanReplay(now); err != nil {
		t.Fatalf("a fresh delivery should be replayable: %v", err)
	}

	erased := newTestDelivery()
	erased.PayloadErased = true
	if err := erased.CanReplay(now); !errors.Is(err, ErrPayloadErased) {
		t.Errorf("expected ErrPayloadErased, got %v", err)
	}

	expired := newTestDelivery()
	past := now.Add(-time.Hour)
	expired.RetentionExpiresAt = &past
	if err := expired.CanReplay(now); !errors.Is(err, ErrPayloadErased) {
		t.Errorf("expected ErrPayloadErased past retention, got %v", err)
	}
}

// ─── §8.2 circuit breaker and bulkheads ──────────────────────────────────────

func TestBreaker_OpensAtFiftyPercentOverTwenty(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	r := NewBreakerRegistry(10, 50)
	r.now = func() time.Time { return now }

	// Nine failures: below the ten-observation minimum, so still CLOSED.
	for i := 0; i < 9; i++ {
		if _, admitted := r.Admit("ep", "tenant"); !admitted {
			t.Fatalf("attempt %d was refused while CLOSED", i)
		}
		r.Release("ep", "tenant", false)
	}
	if got := r.State("ep"); got != BreakerClosed {
		t.Fatalf("expected CLOSED below the observation minimum, got %s", got)
	}

	// Tenth failure reaches both thresholds.
	if _, admitted := r.Admit("ep", "tenant"); !admitted {
		t.Fatal("tenth attempt refused")
	}
	r.Release("ep", "tenant", false)
	if got := r.State("ep"); got != BreakerOpen {
		t.Fatalf("expected OPEN at 100%% failure over 10 observations, got %s", got)
	}

	// While OPEN, attempts are refused — and a refusal is not an attempt.
	if _, admitted := r.Admit("ep", "tenant"); admitted {
		t.Fatal("an OPEN breaker admitted an attempt")
	}
}

func TestBreaker_StaysClosedBelowFailureRatio(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	r := NewBreakerRegistry(10, 50)
	r.now = func() time.Time { return now }

	// 6 successes, 4 failures over 10 observations = 40%, below the 50% threshold.
	for i := 0; i < 10; i++ {
		r.Admit("ep", "tenant")
		r.Release("ep", "tenant", i%10 >= 4)
	}
	if got := r.State("ep"); got != BreakerClosed {
		t.Fatalf("expected CLOSED at 40%% failure, got %s", got)
	}
}

// §8.2: HALF_OPEN after 60s, one probe at a time, three consecutive successes to
// close, a failed probe re-opens and doubles the cooldown up to 15 minutes.
func TestBreaker_HalfOpenProbeLifecycle(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	r := NewBreakerRegistry(10, 50)
	r.now = func() time.Time { return now }

	for i := 0; i < 10; i++ {
		r.Admit("ep", "tenant")
		r.Release("ep", "tenant", false)
	}
	if r.State("ep") != BreakerOpen {
		t.Fatal("breaker did not open")
	}

	// Not yet 60 seconds.
	now = now.Add(30 * time.Second)
	if got := r.State("ep"); got != BreakerOpen {
		t.Fatalf("expected still OPEN after 30s, got %s", got)
	}

	now = now.Add(31 * time.Second)
	if got := r.State("ep"); got != BreakerHalfOpen {
		t.Fatalf("expected HALF_OPEN after 60s, got %s", got)
	}

	// Exactly one probe in flight.
	if _, admitted := r.Admit("ep", "tenant"); !admitted {
		t.Fatal("the first probe was refused")
	}
	if _, admitted := r.Admit("ep", "tenant"); admitted {
		t.Fatal("a second concurrent probe was admitted")
	}

	// Two successes are not enough.
	r.Release("ep", "tenant", true)
	r.Admit("ep", "tenant")
	r.Release("ep", "tenant", true)
	if got := r.State("ep"); got != BreakerHalfOpen {
		t.Fatalf("expected still HALF_OPEN after two probes, got %s", got)
	}

	// Third consecutive success closes it.
	r.Admit("ep", "tenant")
	r.Release("ep", "tenant", true)
	if got := r.State("ep"); got != BreakerClosed {
		t.Fatalf("expected CLOSED after three successful probes, got %s", got)
	}
}

func TestBreaker_FailedProbeReopensAndDoublesCooldown(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	r := NewBreakerRegistry(10, 50)
	r.now = func() time.Time { return now }

	for i := 0; i < 10; i++ {
		r.Admit("ep", "tenant")
		r.Release("ep", "tenant", false)
	}
	now = now.Add(61 * time.Second)
	if r.State("ep") != BreakerHalfOpen {
		t.Fatal("expected HALF_OPEN")
	}
	r.Admit("ep", "tenant")
	r.Release("ep", "tenant", false) // failed probe
	if got := r.State("ep"); got != BreakerOpen {
		t.Fatalf("a failed probe must re-open the breaker, got %s", got)
	}

	// Cooldown has doubled to 120s, so 61s is no longer enough.
	now = now.Add(61 * time.Second)
	if got := r.State("ep"); got != BreakerOpen {
		t.Fatalf("expected the cooldown to have doubled, got %s", got)
	}
	now = now.Add(60 * time.Second)
	if got := r.State("ep"); got != BreakerHalfOpen {
		t.Fatalf("expected HALF_OPEN after the doubled cooldown, got %s", got)
	}
}

// §8.2: per-endpoint concurrency default of 10 in-flight.
func TestBreaker_PerEndpointBulkhead(t *testing.T) {
	r := NewBreakerRegistry(10, 100)
	for i := 0; i < 10; i++ {
		if _, admitted := r.Admit("ep", "tenant"); !admitted {
			t.Fatalf("in-flight %d refused below the limit", i)
		}
	}
	if _, admitted := r.Admit("ep", "tenant"); admitted {
		t.Fatal("the 11th concurrent attempt was admitted past a limit of 10")
	}
	r.Release("ep", "tenant", true)
	if _, admitted := r.Admit("ep", "tenant"); !admitted {
		t.Fatal("a slot was not freed on release")
	}
}

// A failing endpoint must not consume capacity that healthy tenants need.
func TestBreaker_PerTenantBulkheadIsolatesTenants(t *testing.T) {
	r := NewBreakerRegistry(10, 10)
	for i := 0; i < 10; i++ {
		r.Admit("ep-a", "tenant-1")
	}
	if _, admitted := r.Admit("ep-b", "tenant-1"); admitted {
		t.Fatal("tenant-1 exceeded its own bulkhead")
	}
	if _, admitted := r.Admit("ep-c", "tenant-2"); !admitted {
		t.Fatal("tenant-2 was blocked by tenant-1's usage")
	}
}
