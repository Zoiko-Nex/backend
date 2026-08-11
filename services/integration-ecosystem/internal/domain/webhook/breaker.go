package webhook

import (
	"sync"
	"time"
)

// Circuit breaker and bulkhead per ED-2026-08 §8.2.
//
//	OPEN       when failure rate ≥50% over the most recent 20 ACTUAL delivery
//	           attempts, with at least 10 observations. Calls suppressed while
//	           OPEN do not count as attempts — otherwise suppression would feed
//	           its own failure statistics and the breaker could never recover.
//	HALF_OPEN  after 60 seconds, with ONE controlled probe. Three consecutive
//	           successful probes close it. A failed probe re-opens and doubles
//	           the probe interval, capped at 15 minutes.
//
// Critically: "Breaker state never deletes events." An OPEN breaker defers
// delivery; it does not consume an attempt or shorten the recovery deadline.
const (
	BreakerClosed   = "CLOSED"
	BreakerOpen     = "OPEN"
	BreakerHalfOpen = "HALF_OPEN"

	breakerWindow          = 20
	breakerMinObservations = 10
	breakerFailureRatio    = 0.5
	breakerInitialCooldown = 60 * time.Second
	breakerMaxCooldown     = 15 * time.Minute
	breakerProbesToClose   = 3
)

// endpointBreaker is the per-endpoint state.
type endpointBreaker struct {
	state string
	// outcomes is a ring of the most recent actual attempts (true = failure).
	outcomes []bool
	// openedAt / cooldown drive the HALF_OPEN transition.
	openedAt time.Time
	cooldown time.Duration
	// probeInFlight ensures HALF_OPEN admits exactly one probe at a time.
	probeInFlight   bool
	probeSuccesses  int
	lastTransition  time.Time
}

// BreakerRegistry holds breaker state for every endpoint, plus the §8.2
// bulkheads.
//
// State is per process, like the connector rate limiter. With several replicas
// each holds its own view, so the effective tolerance is wider than configured;
// a shared store is the horizontal-scaling follow-up. Recorded as a known
// limitation rather than left implicit.
type BreakerRegistry struct {
	mu       sync.Mutex
	byEndpoint map[string]*endpointBreaker

	// perEndpointLimit is the §8.2 default of 10 in-flight requests.
	perEndpointLimit int
	// perTenantLimit stops one tenant's failing endpoints consuming global
	// worker capacity and blocking healthy tenants.
	perTenantLimit int

	inFlightEndpoint map[string]int
	inFlightTenant   map[string]int

	now func() time.Time
}

func NewBreakerRegistry(perEndpointLimit, perTenantLimit int) *BreakerRegistry {
	if perEndpointLimit <= 0 {
		perEndpointLimit = 10
	}
	if perTenantLimit <= 0 {
		perTenantLimit = 50
	}
	return &BreakerRegistry{
		byEndpoint:       make(map[string]*endpointBreaker),
		perEndpointLimit: perEndpointLimit,
		perTenantLimit:   perTenantLimit,
		inFlightEndpoint: make(map[string]int),
		inFlightTenant:   make(map[string]int),
		now:              time.Now,
	}
}

// State returns the breaker state to record on the DeliveryAttempt (§7.2).
func (r *BreakerRegistry) State(endpointID string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	b := r.get(endpointID)
	r.maybeHalfOpen(b)
	return b.state
}

// Admit decides whether an attempt may proceed now.
//
// Returns the breaker state observed and whether the attempt is admitted. A
// refusal is never a failure: the caller must re-queue the delivery, leaving its
// recovery deadline untouched.
func (r *BreakerRegistry) Admit(endpointID, tenantID string) (state string, admitted bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	b := r.get(endpointID)
	r.maybeHalfOpen(b)

	switch b.state {
	case BreakerOpen:
		return BreakerOpen, false
	case BreakerHalfOpen:
		// Exactly one probe at a time.
		if b.probeInFlight {
			return BreakerHalfOpen, false
		}
	}

	if r.inFlightEndpoint[endpointID] >= r.perEndpointLimit {
		return b.state, false
	}
	if r.inFlightTenant[tenantID] >= r.perTenantLimit {
		return b.state, false
	}

	if b.state == BreakerHalfOpen {
		b.probeInFlight = true
	}
	r.inFlightEndpoint[endpointID]++
	r.inFlightTenant[tenantID]++
	return b.state, true
}

// Release records the outcome of an admitted attempt and frees its slot.
func (r *BreakerRegistry) Release(endpointID, tenantID string, success bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if n := r.inFlightEndpoint[endpointID]; n > 0 {
		r.inFlightEndpoint[endpointID] = n - 1
	}
	if n := r.inFlightTenant[tenantID]; n > 0 {
		r.inFlightTenant[tenantID] = n - 1
	}

	b := r.get(endpointID)
	now := r.now()

	if b.state == BreakerHalfOpen {
		b.probeInFlight = false
		if success {
			b.probeSuccesses++
			if b.probeSuccesses >= breakerProbesToClose {
				b.state = BreakerClosed
				b.outcomes = nil
				b.probeSuccesses = 0
				b.cooldown = 0
				b.lastTransition = now
			}
		} else {
			// A failed probe re-opens and doubles the cooldown, capped.
			b.state = BreakerOpen
			b.openedAt = now
			b.probeSuccesses = 0
			b.cooldown = nextCooldown(b.cooldown)
			b.lastTransition = now
		}
		return
	}

	// CLOSED: record the observation and re-evaluate.
	b.outcomes = append(b.outcomes, !success)
	if len(b.outcomes) > breakerWindow {
		b.outcomes = b.outcomes[len(b.outcomes)-breakerWindow:]
	}
	if len(b.outcomes) < breakerMinObservations {
		return
	}
	failures := 0
	for _, failed := range b.outcomes {
		if failed {
			failures++
		}
	}
	if float64(failures)/float64(len(b.outcomes)) >= breakerFailureRatio {
		b.state = BreakerOpen
		b.openedAt = now
		b.cooldown = breakerInitialCooldown
		b.probeSuccesses = 0
		b.lastTransition = now
	}
}

// Forget drops an endpoint's state, for a deleted subscription.
func (r *BreakerRegistry) Forget(endpointID string) {
	r.mu.Lock()
	delete(r.byEndpoint, endpointID)
	delete(r.inFlightEndpoint, endpointID)
	r.mu.Unlock()
}

// TripOpen forces the breaker open. Used when the endpoint is suspended, so no
// further probes are made against a retired destination.
func (r *BreakerRegistry) TripOpen(endpointID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	b := r.get(endpointID)
	b.state = BreakerOpen
	b.openedAt = r.now()
	if b.cooldown == 0 {
		b.cooldown = breakerInitialCooldown
	}
}

func (r *BreakerRegistry) get(endpointID string) *endpointBreaker {
	b, ok := r.byEndpoint[endpointID]
	if !ok {
		b = &endpointBreaker{state: BreakerClosed, lastTransition: r.now()}
		r.byEndpoint[endpointID] = b
	}
	return b
}

// maybeHalfOpen promotes OPEN → HALF_OPEN once the cooldown has elapsed.
func (r *BreakerRegistry) maybeHalfOpen(b *endpointBreaker) {
	if b.state != BreakerOpen {
		return
	}
	cooldown := b.cooldown
	if cooldown <= 0 {
		cooldown = breakerInitialCooldown
	}
	if r.now().Sub(b.openedAt) >= cooldown {
		b.state = BreakerHalfOpen
		b.probeInFlight = false
		b.probeSuccesses = 0
		b.lastTransition = r.now()
	}
}

func nextCooldown(current time.Duration) time.Duration {
	if current <= 0 {
		return breakerInitialCooldown
	}
	next := current * 2
	if next > breakerMaxCooldown {
		return breakerMaxCooldown
	}
	return next
}
