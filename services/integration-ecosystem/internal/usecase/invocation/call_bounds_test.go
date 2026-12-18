package invocation

import (
	"testing"
	"time"
)

// One attempt never exceeds the connector ceiling, even for an operation whose
// own limit was registered larger: StaleClaimAfter depends on it.
func TestAttemptTimeoutIsCapped(t *testing.T) {
	def := 5 * time.Second
	cases := []struct {
		name                     string
		connectorMs, operationMs int
		want                     time.Duration
	}{
		{"default", 0, 0, def},
		{"connector", 30000, 0, 30 * time.Second},
		{"operation overrides connector", 30000, 10000, 10 * time.Second},
		{"operation over the ceiling", 30000, 10 * 60 * 1000, MaxAttemptTimeout},
		{"connector over the ceiling", 10 * 60 * 1000, 0, MaxAttemptTimeout},
	}
	for _, c := range cases {
		if got := attemptTimeout(def, c.connectorMs, c.operationMs); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// More attempts than the ceiling are clamped, so a misconfiguration that got
// past config validation still cannot stretch a call past StaleClaimAfter.
func TestMaxAttemptsIsClampedToTheCeiling(t *testing.T) {
	for in, want := range map[int]int{0: 3, 2: 2, 3: 3, 10: MaxAttemptsCeiling} {
		u := NewUsecase(nil, nil, nil, nil, nil, nil, nil, nil, Options{MaxAttempts: in}, nil).(*usecase)
		if u.opts.MaxAttempts != want {
			t.Errorf("MaxAttempts %d became %d, want %d", in, u.opts.MaxAttempts, want)
		}
	}
}

// The longest call stays well inside the stale threshold: three attempts at the
// ceiling, two maximal backoffs and two logins.
func TestTheLongestCallEndsBeforeItsClaimLooksStale(t *testing.T) {
	const maxBackoff, nexusLogin = 30 * time.Second, 60 * time.Second
	longest := MaxAttemptsCeiling*MaxAttemptTimeout + (MaxAttemptsCeiling-1)*maxBackoff + 2*nexusLogin
	if longest >= StaleClaimAfter*2/3 {
		t.Fatalf("a call may last %v, too close to StaleClaimAfter (%v)", longest, StaleClaimAfter)
	}
}
