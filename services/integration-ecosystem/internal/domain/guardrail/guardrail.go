package guardrail

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
)

// ─── UAT mode ────────────────────────────────────────────────────────────────

const (
	// UATProviderSandbox: the provider has a sandbox; UAT uses its credentials.
	UATProviderSandbox = "PROVIDER_SANDBOX"
	// UATProductionTestSubscribers: no sandbox (MVNOC Nexus); UAT is production
	// traffic confined to registered test subscribers.
	UATProductionTestSubscribers = "PRODUCTION_TEST_SUBSCRIBERS"
)

var uatModes = []string{UATProviderSandbox, UATProductionTestSubscribers}

// UATModes lists the accepted uat_mode values.
func UATModes() []string { return slices.Clone(uatModes) }

// ValidUATMode reports whether a uat_mode value is known.
func ValidUATMode(mode string) bool { return slices.Contains(uatModes, mode) }

// ─── Test subscribers (§15) ──────────────────────────────────────────────────

var (
	ErrNotATestSubscriber = errors.New("until the connector is ACTIVE it may only change registered test subscribers; register this subscriber as a test subscriber or activate the connector") // ZN-INT-IDD-001 §15
	ErrNoSubscriberInCall = errors.New("before ACTIVE a state-changing call must name the test subscriber it targets; this one names none")
	ErrLabelRequired      = errors.New("a test subscriber needs a label saying what the SIM is for")
)

// TestSubscriber is one registered UAT subscriber. The identifier itself is
// never stored or returned; Last4 is enough to recognise it.
type TestSubscriber struct {
	TestSubscriberID string         `json:"test_subscriber_id"`
	ConnectorID      string         `json:"connector_id"`
	IdentifierType   IdentifierType `json:"identifier_type"`
	Last4            string         `json:"identifier_last4"`
	Label            string         `json:"label"`
	ExpiresAt        *time.Time     `json:"expires_at,omitempty"`
	CreatedAt        time.Time      `json:"created_at"`
	CreatedBy        string         `json:"created_by"`
}

// TestSubscriberRepository stores the UAT allowlist. Tenant-scoped by context.
type TestSubscriberRepository interface {
	List(ctx context.Context, connectorID string) ([]TestSubscriber, error)
	Add(ctx context.Context, connectorID, actor, label string, key SubscriberKey, expiresAt *time.Time) (*TestSubscriber, error)
	Remove(ctx context.Context, connectorID, testSubscriberID, actor string) error
	// Registered reports whether a key is an active, unexpired test subscriber.
	Registered(ctx context.Context, connectorID string, key SubscriberKey) (bool, error)
}

// ─── Rate policies (§9) ──────────────────────────────────────────────────────

const (
	ScopeConnector  = "CONNECTOR"
	ScopeSubscriber = "SUBSCRIBER"
	// AppliesAnyWrite matches every operation that changes provider state.
	AppliesAnyWrite = "ANY_WRITE"
)

var (
	ErrInvalidPolicy   = errors.New("a rate policy needs a name, a scope of CONNECTOR or SUBSCRIBER, what it applies to, a positive limit and window, and a source")
	ErrRateLimited     = errors.New("refused before dispatch by the provider's rate policy")
	ErrPolicyNotFound  = errors.New("rate policy not found")
	ErrConnectorAbsent = errors.New("connector not found")
)

// RatePolicy is one provider limit.
type RatePolicy struct {
	RatePolicyID       string   `json:"rate_policy_id"`
	ConnectorID        string   `json:"connector_id"`
	PolicyName         string   `json:"policy_name"`
	Scope              string   `json:"scope"`
	AppliesTo          []string `json:"applies_to"`
	MaxRequests        int      `json:"max_requests"`
	WindowSeconds      int      `json:"window_seconds"`
	MinIntervalSeconds int      `json:"min_interval_seconds"`
	// SourceReference says where the number came from, e.g. "MVNOC answer #4,
	// 2026-10-21". A limit nobody can trace is a limit nobody can defend.
	SourceReference string    `json:"source_reference"`
	Version         int       `json:"version"`
	UpdatedAt       time.Time `json:"updated_at"`
	UpdatedBy       string    `json:"updated_by"`
}

// Validate checks a policy before it is stored.
func (p *RatePolicy) Validate() error {
	p.PolicyName = strings.TrimSpace(p.PolicyName)
	p.Scope = strings.ToUpper(strings.TrimSpace(p.Scope))
	p.SourceReference = strings.TrimSpace(p.SourceReference)
	var applies []string
	for _, a := range p.AppliesTo {
		if a = strings.ToUpper(strings.TrimSpace(a)); a != "" {
			applies = append(applies, a)
		}
	}
	p.AppliesTo = applies
	if p.PolicyName == "" || (p.Scope != ScopeConnector && p.Scope != ScopeSubscriber) ||
		len(p.AppliesTo) == 0 || p.MaxRequests <= 0 || p.WindowSeconds <= 0 ||
		p.MinIntervalSeconds < 0 || p.SourceReference == "" {
		return ErrInvalidPolicy
	}
	return nil
}

// Applies reports whether the policy counts a call with this effect class.
func (p RatePolicy) Applies(effect string, mutates bool) bool {
	for _, a := range p.AppliesTo {
		if a == effect || (a == AppliesAnyWrite && mutates) {
			return true
		}
	}
	return false
}

// RatePolicyRepository stores policies. Tenant-scoped by context.
type RatePolicyRepository interface {
	List(ctx context.Context, connectorID string) ([]RatePolicy, error)
	// Upsert creates or replaces the policy with this name on the connector.
	Upsert(ctx context.Context, connectorID, actor string, p RatePolicy) (*RatePolicy, error)
	Remove(ctx context.Context, connectorID, ratePolicyID, actor string) error
}

// Reservation is one slot to take: a policy and the bucket it counts in.
type Reservation struct {
	Policy    RatePolicy
	BucketKey string
}

// Refusal says which policy refused and when the bucket has room again.
type Refusal struct {
	Policy     RatePolicy
	RetryAfter time.Duration
	Reason     string
}

func (r *Refusal) Error() string {
	return ErrRateLimited.Error() + ": " + r.Policy.PolicyName + " — " + r.Reason
}
func (r *Refusal) Unwrap() error { return ErrRateLimited }

// Limiter takes reservations atomically across replicas: all of them, or none
// and a Refusal.
type Limiter interface {
	Reserve(ctx context.Context, reservations []Reservation) error
}

// ─── Brand authorizations (§3) ───────────────────────────────────────────────

var (
	ErrBrandNotAuthorized   = errors.New("this brand is not authorised by the carrier to provision through this connector; record the carrier's reseller approval for the brand first") // ZN-INT-IDD-001 §3 (T-Mobile Third-Party Reseller approval)
	ErrInvalidAuthorization = errors.New("a brand authorization needs a brand id, the carrier's approval reference and the date it was granted")
)

// BrandAuthorization records a carrier's approval for a sub-brand.
type BrandAuthorization struct {
	BrandAuthorizationID   string     `json:"brand_authorization_id"`
	ConnectorID            string     `json:"connector_id"`
	BrandID                string     `json:"brand_id"`
	AuthorizationReference string     `json:"authorization_reference"`
	AuthorizedOn           time.Time  `json:"authorized_on"`
	ExpiresOn              *time.Time `json:"expires_on,omitempty"`
	CreatedAt              time.Time  `json:"created_at"`
	CreatedBy              string     `json:"created_by"`
}

// Validate checks an authorization before it is stored.
func (a *BrandAuthorization) Validate() error {
	a.BrandID = strings.TrimSpace(a.BrandID)
	a.AuthorizationReference = strings.TrimSpace(a.AuthorizationReference)
	if a.BrandID == "" || a.AuthorizationReference == "" || a.AuthorizedOn.IsZero() {
		return ErrInvalidAuthorization
	}
	return nil
}

// BrandAuthorizationRepository stores authorizations. Tenant-scoped by context.
type BrandAuthorizationRepository interface {
	List(ctx context.Context, connectorID string) ([]BrandAuthorization, error)
	Add(ctx context.Context, connectorID, actor string, a BrandAuthorization) (*BrandAuthorization, error)
	Revoke(ctx context.Context, connectorID, brandAuthorizationID, actor string) error
	// Authorized reports whether brandID holds an active, unexpired authorization.
	Authorized(ctx context.Context, connectorID, brandID string, on time.Time) (bool, error)
}
