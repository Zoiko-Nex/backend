package invocation

import (
	"testing"
	"time"
)

func TestRateLimiter_UnlimitedWhenNoLimitSet(t *testing.T) {
	rl := NewRateLimiter()
	for i := 0; i < 1000; i++ {
		if !rl.Allow("conn", 0) {
			t.Fatalf("call %d refused when the limit is 0 (unlimited)", i)
		}
	}
	if !rl.Allow("conn", -5) {
		t.Fatal("a negative limit should also mean unlimited, matching the NULL column")
	}
}

func TestRateLimiter_EnforcesBudgetThenRefills(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	rl := NewRateLimiter()
	rl.now = func() time.Time { return now }

	// 60/min = 1/s, bucket starts full.
	for i := 0; i < 60; i++ {
		if !rl.Allow("conn", 60) {
			t.Fatalf("call %d refused while the bucket should still hold tokens", i)
		}
	}
	if rl.Allow("conn", 60) {
		t.Fatal("expected the 61st call to be refused with an empty bucket")
	}

	// Two seconds later, two tokens are back.
	now = now.Add(2 * time.Second)
	if !rl.Allow("conn", 60) {
		t.Fatal("expected a refilled token to be available")
	}
	if !rl.Allow("conn", 60) {
		t.Fatal("expected the second refilled token to be available")
	}
	if rl.Allow("conn", 60) {
		t.Fatal("expected the bucket to be empty again")
	}
}

// The limit protects the provider contract, which is per connection — so one
// connector exhausting its budget must not affect another.
func TestRateLimiter_IsolatesConnectors(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	rl := NewRateLimiter()
	rl.now = func() time.Time { return now }

	if !rl.Allow("conn-a", 1) {
		t.Fatal("first call to conn-a refused")
	}
	if rl.Allow("conn-a", 1) {
		t.Fatal("conn-a should be exhausted")
	}
	if !rl.Allow("conn-b", 1) {
		t.Fatal("conn-b was affected by conn-a's usage")
	}
}

// A fixed window would allow double the intended rate across the boundary. The
// token bucket must not.
func TestRateLimiter_NoBoundaryBurst(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	rl := NewRateLimiter()
	rl.now = func() time.Time { return now }

	// Drain the initial 60.
	for i := 0; i < 60; i++ {
		rl.Allow("conn", 60)
	}
	// Jump a whole minute: a fixed-window counter would reset and grant 60 more
	// immediately. The bucket caps at its capacity, so 60 is the most available —
	// and critically, not 120 within a two-second span.
	now = now.Add(time.Minute)
	granted := 0
	for i := 0; i < 200; i++ {
		if rl.Allow("conn", 60) {
			granted++
		}
	}
	if granted > 60 {
		t.Fatalf("granted %d calls after a one-minute idle period, expected at most 60", granted)
	}
}

func TestRateLimiter_PicksUpChangedLimit(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	rl := NewRateLimiter()
	rl.now = func() time.Time { return now }

	for i := 0; i < 10; i++ {
		if !rl.Allow("conn", 10) {
			t.Fatalf("call %d refused within the original limit", i)
		}
	}
	if rl.Allow("conn", 10) {
		t.Fatal("expected exhaustion at the original limit")
	}

	// An operator lowers the limit: capacity must shrink, not silently keep the
	// old ceiling.
	if rl.Allow("conn", 5) {
		t.Fatal("expected the tightened limit to stay exhausted")
	}
}

func TestRateLimiter_Forget(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	rl := NewRateLimiter()
	rl.now = func() time.Time { return now }

	rl.Allow("conn", 1)
	if rl.Allow("conn", 1) {
		t.Fatal("expected exhaustion")
	}
	rl.Forget("conn")
	if !rl.Allow("conn", 1) {
		t.Fatal("expected a fresh bucket after Forget")
	}
}
