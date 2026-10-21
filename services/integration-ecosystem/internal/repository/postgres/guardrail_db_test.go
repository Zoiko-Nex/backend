package postgres

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	"zoikonex/integration-ecosystem/internal/domain/onboarding"
)

func subscriberKey(t *testing.T, msisdn string) guardrail.SubscriberKey {
	t.Helper()
	h, err := guardrail.NewHasher([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	k, err := h.Key(guardrail.SubscriberRef{Type: guardrail.IdentifierMSISDN, Value: msisdn})
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// MVNOC: at most 20 provisioning calls per subscriber per hour. The limit must
// hold for the service, not per replica — so concurrent reservations racing for
// the last slots must not overshoot.
func TestLimiterHoldsUnderConcurrency(t *testing.T) {
	pool := testPool(t)
	repo := NewGuardrailRepository(pool)
	tenant := uuid.NewString()
	ctx := tenantCtx(tenant)
	connector := createTestConnector(t, pool, tenant)

	policy, err := repo.RatePolicies().Upsert(ctx, connector, "ops", guardrail.RatePolicy{
		PolicyName: "provisioning per subscriber", Scope: guardrail.ScopeSubscriber,
		AppliesTo: []string{guardrail.AppliesAnyWrite}, MaxRequests: 20, WindowSeconds: 3600,
		SourceReference: "MVNOC answer #4, 2026-10-21",
	})
	if err != nil {
		t.Fatal(err)
	}
	bucket := subscriberKey(t, "2065550100").HMAC

	var wg sync.WaitGroup
	var mu sync.Mutex
	granted, refused := 0, 0
	for range 30 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := repo.Limiter().Reserve(ctx, []guardrail.Reservation{{Policy: *policy, BucketKey: bucket}})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				granted++
			case errors.Is(err, guardrail.ErrRateLimited):
				refused++
			default:
				t.Errorf("unexpected: %v", err)
			}
		}()
	}
	wg.Wait()
	if granted != 20 || refused != 10 {
		t.Fatalf("granted %d, refused %d; want exactly 20 and 10", granted, refused)
	}

	// Another subscriber has its own budget.
	other := subscriberKey(t, "2065550199").HMAC
	if err := repo.Limiter().Reserve(ctx, []guardrail.Reservation{{Policy: *policy, BucketKey: other}}); err != nil {
		t.Fatalf("a different subscriber was refused: %v", err)
	}
}

// MVNOC: provisioning calls for one subscriber 3–5 seconds apart may fail.
func TestLimiterEnforcesMinimumSpacing(t *testing.T) {
	pool := testPool(t)
	repo := NewGuardrailRepository(pool)
	tenant := uuid.NewString()
	ctx := tenantCtx(tenant)
	connector := createTestConnector(t, pool, tenant)

	policy, err := repo.RatePolicies().Upsert(ctx, connector, "ops", guardrail.RatePolicy{
		PolicyName: "spacing", Scope: guardrail.ScopeSubscriber, AppliesTo: []string{guardrail.AppliesAnyWrite},
		MaxRequests: 100, WindowSeconds: 3600, MinIntervalSeconds: 5, SourceReference: "MVNOC answer #4",
	})
	if err != nil {
		t.Fatal(err)
	}
	res := []guardrail.Reservation{{Policy: *policy, BucketKey: "sub-1"}}
	if err := repo.Limiter().Reserve(ctx, res); err != nil {
		t.Fatal(err)
	}
	err = repo.Limiter().Reserve(ctx, res)
	var refusal *guardrail.Refusal
	if !errors.As(err, &refusal) || refusal.RetryAfter <= 0 || refusal.RetryAfter > 5*time.Second {
		t.Fatalf("a call inside the 5 s gap must be refused with a retry-after, got %v", err)
	}
}

// Either every policy gets its slot or none does: a call refused by one policy
// must not have consumed another's budget.
func TestLimiterReservesAllOrNothing(t *testing.T) {
	pool := testPool(t)
	repo := NewGuardrailRepository(pool)
	tenant := uuid.NewString()
	ctx := tenantCtx(tenant)
	connector := createTestConnector(t, pool, tenant)

	wide, _ := repo.RatePolicies().Upsert(ctx, connector, "ops", guardrail.RatePolicy{
		PolicyName: "wide", Scope: guardrail.ScopeConnector, AppliesTo: []string{"BATCH_SUBMIT"},
		MaxRequests: 10, WindowSeconds: 60, SourceReference: "test"})
	narrow, _ := repo.RatePolicies().Upsert(ctx, connector, "ops", guardrail.RatePolicy{
		PolicyName: "narrow", Scope: guardrail.ScopeConnector, AppliesTo: []string{"BATCH_SUBMIT"},
		MaxRequests: 1, WindowSeconds: 60, SourceReference: "test"})

	both := []guardrail.Reservation{{Policy: *wide, BucketKey: connector}, {Policy: *narrow, BucketKey: connector}}
	if err := repo.Limiter().Reserve(ctx, both); err != nil {
		t.Fatal(err)
	}
	if err := repo.Limiter().Reserve(ctx, both); !errors.Is(err, guardrail.ErrRateLimited) {
		t.Fatalf("narrow policy should refuse: %v", err)
	}
	var used int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM integration.rate_policy_usage
	                              WHERE connector_id = $1 AND policy_name = $2`, connector, wide.PolicyName).Scan(&used); err != nil {
		t.Fatal(err)
	}
	if used != 1 {
		t.Fatalf("the refused call consumed the wide policy's budget: %d used", used)
	}
}

func TestRatePolicyUpsertKeepsHistory(t *testing.T) {
	pool := testPool(t)
	repo := NewGuardrailRepository(pool)
	tenant := uuid.NewString()
	ctx := tenantCtx(tenant)
	connector := createTestConnector(t, pool, tenant)

	p := guardrail.RatePolicy{PolicyName: "bulk", Scope: guardrail.ScopeConnector, AppliesTo: []string{"BATCH_SUBMIT"},
		MaxRequests: 4, WindowSeconds: 1, SourceReference: "MVNOC answer #4"}
	if _, err := repo.RatePolicies().Upsert(ctx, connector, "ops", p); err != nil {
		t.Fatal(err)
	}
	p.MaxRequests = 3
	updated, err := repo.RatePolicies().Upsert(ctx, connector, "ops2", p)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Version != 2 || updated.MaxRequests != 3 {
		t.Fatalf("got %+v", updated)
	}
	list, _ := repo.RatePolicies().List(ctx, connector)
	if len(list) != 1 {
		t.Fatalf("one active policy per name, got %d", len(list))
	}
	var history int
	_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM integration.connector_rate_policies WHERE connector_id = $1`, connector).Scan(&history)
	if history != 2 {
		t.Fatalf("the superseded limit must be kept as history, found %d rows", history)
	}
}

func TestTestSubscribersAreScopedAndExpire(t *testing.T) {
	pool := testPool(t)
	repo := NewGuardrailRepository(pool)
	tenant := uuid.NewString()
	ctx := tenantCtx(tenant)
	connector := createTestConnector(t, pool, tenant)
	subs := repo.TestSubscribers()

	key := subscriberKey(t, "2065550100")
	added, err := subs.Add(ctx, connector, "ops", "UAT SIM 1", key, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := subs.Registered(ctx, connector, key); !ok {
		t.Fatal("registered subscriber not found")
	}
	if _, err := subs.Add(ctx, connector, "ops", "dup", key, nil); !errors.Is(err, ErrTestSubscriberExists) {
		t.Fatalf("duplicate registration: %v", err)
	}
	if ok, _ := subs.Registered(tenantCtx(uuid.NewString()), connector, key); ok {
		t.Fatal("another tenant saw this connector's test subscriber")
	}

	past := time.Now().Add(-time.Hour)
	expiredKey := subscriberKey(t, "2065550111")
	if _, err := subs.Add(ctx, connector, "ops", "expired SIM", expiredKey, &past); err != nil {
		t.Fatal(err)
	}
	if ok, _ := subs.Registered(ctx, connector, expiredKey); ok {
		t.Fatal("an expired test subscriber still counts")
	}

	if err := subs.Remove(ctx, connector, added.TestSubscriberID, "ops"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := subs.Registered(ctx, connector, key); ok {
		t.Fatal("a removed test subscriber still counts")
	}
}

func TestBrandAuthorizationWindow(t *testing.T) {
	pool := testPool(t)
	repo := NewGuardrailRepository(pool)
	tenant := uuid.NewString()
	ctx := tenantCtx(tenant)
	connector := createTestConnector(t, pool, tenant)
	brand := uuid.NewString()
	auths := repo.BrandAuthorizations()

	today := time.Now().UTC().Truncate(24 * time.Hour)
	expires := today.AddDate(0, 6, 0)
	if _, err := auths.Add(ctx, connector, "ops", guardrail.BrandAuthorization{
		BrandID: brand, AuthorizationReference: "TMO-TPR-2026-0142", AuthorizedOn: today, ExpiresOn: &expires,
	}); err != nil {
		t.Fatal(err)
	}
	if ok, _ := auths.Authorized(ctx, connector, brand, today); !ok {
		t.Fatal("authorised brand refused")
	}
	if ok, _ := auths.Authorized(ctx, connector, brand, expires.AddDate(0, 0, 1)); ok {
		t.Fatal("an expired authorization still counts")
	}
	if ok, _ := auths.Authorized(ctx, connector, uuid.NewString(), today); ok {
		t.Fatal("an unknown brand was authorised")
	}
}

// Two staff (or the wizard and the modal) used to be able to open parallel
// activation requests; one was acted on and the other lingered.
func TestOnlyOneOpenActivationRequest(t *testing.T) {
	pool := testPool(t)
	tenant := uuid.NewString()
	ctx := tenantCtx(tenant)
	connector := createTestConnector(t, pool, tenant)
	repo := NewActivationRepository(pool)

	open := func() *onboarding.Activation {
		now := time.Now().UTC()
		return &onboarding.Activation{
			ActivationID: uuid.NewString(), ConnectorID: connector, TenantID: tenant,
			Environment: onboarding.EnvSandbox, MakerIdentity: "maker", MakerAt: now,
			QualificationStatus: onboarding.QualPending, State: onboarding.ActDraft,
			CreatedAt: now, UpdatedAt: now, Version: 1,
		}
	}
	first := open()
	if err := repo.Create(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(ctx, open()); !errors.Is(err, onboarding.ErrActivationAlreadyOpen) {
		t.Fatalf("a second open request was accepted: %v", err)
	}

	// Once the first is closed, a new one may be opened.
	first.State = onboarding.ActRejected
	if err := repo.Update(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(ctx, open()); err != nil {
		t.Fatalf("a new request after the first was closed: %v", err)
	}
}

// Re-applying the provider's policy file (the documented workflow) replaces the
// policy rows; it must not hand every subscriber a fresh budget.
func TestBudgetSurvivesReapplyingThePolicy(t *testing.T) {
	pool := testPool(t)
	repo := NewGuardrailRepository(pool)
	tenant := uuid.NewString()
	ctx := tenantCtx(tenant)
	connector := createTestConnector(t, pool, tenant)

	p := guardrail.RatePolicy{PolicyName: "per-sub", Scope: guardrail.ScopeSubscriber,
		AppliesTo: []string{guardrail.AppliesAnyWrite}, MaxRequests: 2, WindowSeconds: 3600, SourceReference: "test"}
	first, _ := repo.RatePolicies().Upsert(ctx, connector, "ops", p)
	for range 2 {
		if err := repo.Limiter().Reserve(ctx, []guardrail.Reservation{{Policy: *first, BucketKey: "sub"}}); err != nil {
			t.Fatal(err)
		}
	}
	again, _ := repo.RatePolicies().Upsert(ctx, connector, "ops", p)
	if again.RatePolicyID == first.RatePolicyID {
		t.Fatal("expected a new policy row")
	}
	if err := repo.Limiter().Reserve(ctx, []guardrail.Reservation{{Policy: *again, BucketKey: "sub"}}); !errors.Is(err, guardrail.ErrRateLimited) {
		t.Fatalf("re-applying the policy reset the subscriber's budget: %v", err)
	}
}

// After a limit is lowered below what a bucket has already used, Retry-After
// must point at when the bucket is genuinely back under the new limit.
func TestRetryAfterIsRightAfterALimitIsLowered(t *testing.T) {
	pool := testPool(t)
	repo := NewGuardrailRepository(pool)
	tenant := uuid.NewString()
	ctx := tenantCtx(tenant)
	connector := createTestConnector(t, pool, tenant)

	// Three calls spread over the last 30 minutes.
	for _, minutesAgo := range []int{30, 20, 10} {
		if _, err := pool.Exec(ctx, `INSERT INTO integration.rate_policy_usage (tenant_id, connector_id, policy_name, bucket_key, used_at)
		                             VALUES ($1, $2, 'lowered', 'sub', clock_timestamp() - make_interval(mins => $3))`,
			tenant, connector, minutesAgo); err != nil {
			t.Fatal(err)
		}
	}
	// Limit now 1 per hour: room again when the newest call (10 min ago) ages
	// out, in about 50 minutes — not when the oldest does (about 30).
	p, _ := repo.RatePolicies().Upsert(ctx, connector, "ops", guardrail.RatePolicy{PolicyName: "lowered",
		Scope: guardrail.ScopeSubscriber, AppliesTo: []string{guardrail.AppliesAnyWrite}, MaxRequests: 1,
		WindowSeconds: 3600, SourceReference: "test"})
	err := repo.Limiter().Reserve(ctx, []guardrail.Reservation{{Policy: *p, BucketKey: "sub"}})
	var refusal *guardrail.Refusal
	if !errors.As(err, &refusal) {
		t.Fatalf("expected a refusal, got %v", err)
	}
	if refusal.RetryAfter < 49*time.Minute || refusal.RetryAfter > 51*time.Minute {
		t.Fatalf("retry-after %s, want about 50m", refusal.RetryAfter)
	}
}
