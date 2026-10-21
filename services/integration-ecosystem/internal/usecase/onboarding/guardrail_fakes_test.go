package onboarding_test

import (
	"context"
	"errors"
	"sync"
	"time"

	"zoikonex/integration-ecosystem/internal/domain/guardrail"
)

// In-memory guardrail stores. The SQL behaviour (advisory locks, uniqueness,
// tenant predicates) is covered by the repository's database tests; these
// exist so the flow tests can exercise the gateway's decisions.

type memTestSubscribers struct {
	mu   sync.Mutex
	rows map[string]guardrail.SubscriberKey // test_subscriber_id → key
	meta map[string]guardrail.TestSubscriber
}

func newMemTestSubscribers() *memTestSubscribers {
	return &memTestSubscribers{rows: map[string]guardrail.SubscriberKey{}, meta: map[string]guardrail.TestSubscriber{}}
}

func (m *memTestSubscribers) List(_ context.Context, connectorID string) ([]guardrail.TestSubscriber, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []guardrail.TestSubscriber
	for _, s := range m.meta {
		if s.ConnectorID == connectorID {
			out = append(out, s)
		}
	}
	return out, nil
}

func (m *memTestSubscribers) Add(_ context.Context, connectorID, actor, label string, key guardrail.SubscriberKey, expiresAt *time.Time) (*guardrail.TestSubscriber, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := nextID()
	s := guardrail.TestSubscriber{TestSubscriberID: id, ConnectorID: connectorID, IdentifierType: key.Type,
		Last4: key.Last4, Label: label, ExpiresAt: expiresAt, CreatedBy: actor}
	m.rows[id], m.meta[id] = key, s
	return &s, nil
}

func (m *memTestSubscribers) Remove(_ context.Context, _, id, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.rows, id)
	delete(m.meta, id)
	return nil
}

func (m *memTestSubscribers) Registered(_ context.Context, connectorID string, key guardrail.SubscriberKey) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, k := range m.rows {
		if k == key && m.meta[id].ConnectorID == connectorID {
			return true, nil
		}
	}
	return false, nil
}

type memRatePolicies struct{ policies []guardrail.RatePolicy }

func (m *memRatePolicies) List(context.Context, string) ([]guardrail.RatePolicy, error) {
	return m.policies, nil
}
func (m *memRatePolicies) Upsert(_ context.Context, _, _ string, p guardrail.RatePolicy) (*guardrail.RatePolicy, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	p.RatePolicyID = nextID()
	m.policies = append(m.policies, p)
	return &p, nil
}
func (m *memRatePolicies) Remove(context.Context, string, string, string) error { return nil }

// memLimiter counts per bucket with no window: enough to see a policy bite.
type memLimiter struct {
	mu   sync.Mutex
	used map[string]int
}

func (l *memLimiter) Reserve(_ context.Context, reservations []guardrail.Reservation) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.used == nil {
		l.used = map[string]int{}
	}
	for _, r := range reservations {
		if l.used[r.Policy.RatePolicyID+r.BucketKey] >= r.Policy.MaxRequests {
			return &guardrail.Refusal{Policy: r.Policy, RetryAfter: time.Minute, Reason: "test budget spent"}
		}
	}
	for _, r := range reservations {
		l.used[r.Policy.RatePolicyID+r.BucketKey]++
	}
	return nil
}

type memBrandAuthorizations struct{ authorized map[string]bool }

func (m *memBrandAuthorizations) List(context.Context, string) ([]guardrail.BrandAuthorization, error) {
	return nil, nil
}
func (m *memBrandAuthorizations) Add(_ context.Context, _, _ string, a guardrail.BrandAuthorization) (*guardrail.BrandAuthorization, error) {
	m.authorized[a.BrandID] = true
	return &a, nil
}
func (m *memBrandAuthorizations) Revoke(context.Context, string, string, string) error {
	return errors.New("not used")
}
func (m *memBrandAuthorizations) Authorized(_ context.Context, _, brandID string, _ time.Time) (bool, error) {
	return m.authorized[brandID], nil
}
