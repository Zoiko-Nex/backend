package invocation

import (
	"sync"
	"time"
)

// RateLimiter enforces integration.connectors.rate_limit_per_minute, a column
// that existed from the first migration and was never read by anything.
//
// Why per connector and not per tenant: the limit belongs to the provider
// contract. Exceeding it gets ZoikoNex throttled or banned by that provider, so
// the budget has to be defended at the connection, not at the caller.
//
// Implementation is a token bucket refilled continuously rather than a
// fixed-window counter. A fixed window lets a caller spend the whole allowance in
// the last second of one window and again in the first second of the next —
// double the intended rate at the boundary, which is exactly when a provider
// notices.
//
// State is per process. With several replicas the effective ceiling is
// limit × replicas, so a shared (Redis) bucket is the next step once this service
// scales horizontally; the interface is unchanged by that swap.
type RateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*bucket
	now     func() time.Time
}

type bucket struct {
	tokens     float64
	perSecond  float64
	capacity   float64
	lastRefill time.Time
}

func NewRateLimiter() *RateLimiter {
	return &RateLimiter{buckets: make(map[string]*bucket), now: time.Now}
}

// Allow reports whether a call against connectorID may proceed.
// limitPerMinute <= 0 means unlimited, matching the column's NULL semantics.
func (rl *RateLimiter) Allow(connectorID string, limitPerMinute int) bool {
	if limitPerMinute <= 0 {
		return true
	}

	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := rl.now()
	perSecond := float64(limitPerMinute) / 60.0

	b, ok := rl.buckets[connectorID]
	if !ok {
		// Start full: a connector that has been idle should not have its first
		// call after a quiet period rejected.
		b = &bucket{tokens: float64(limitPerMinute), perSecond: perSecond, capacity: float64(limitPerMinute), lastRefill: now}
		rl.buckets[connectorID] = b
	}

	// Pick up a limit changed by an operator without needing a restart.
	if b.capacity != float64(limitPerMinute) {
		b.capacity = float64(limitPerMinute)
		b.perSecond = perSecond
		if b.tokens > b.capacity {
			b.tokens = b.capacity
		}
	}

	elapsed := now.Sub(b.lastRefill).Seconds()
	if elapsed > 0 {
		b.tokens += elapsed * b.perSecond
		if b.tokens > b.capacity {
			b.tokens = b.capacity
		}
		b.lastRefill = now
	}

	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// Forget drops a connector's bucket. Called when a connector is retired so the
// map does not grow without bound over a long uptime.
func (rl *RateLimiter) Forget(connectorID string) {
	rl.mu.Lock()
	delete(rl.buckets, connectorID)
	rl.mu.Unlock()
}
