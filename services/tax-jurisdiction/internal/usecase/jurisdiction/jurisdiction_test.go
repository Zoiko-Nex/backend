package jurisdiction

import (
	"context"
	"errors"
	"sync"
	"testing"

	domain "zoikonex/tax-jurisdiction/internal/domain/jurisdiction"
	"zoikonex/tax-jurisdiction/internal/domain/outbox"
)

// ─── Fakes ──────────────────────────────────────────────────────────────────

type fakePolicyRepo struct {
	mu   sync.Mutex
	byID map[string]*domain.JurisdictionPolicy
	err  error
}

func newFakePolicyRepo() *fakePolicyRepo {
	return &fakePolicyRepo{byID: map[string]*domain.JurisdictionPolicy{}}
}

func (f *fakePolicyRepo) Create(ctx context.Context, p *domain.JurisdictionPolicy) error {
	if f.err != nil {
		return f.err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := *p
	f.byID[p.ID] = &cp
	return nil
}

func (f *fakePolicyRepo) GetByID(ctx context.Context, tenantID, id string) (*domain.JurisdictionPolicy, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.byID[id]
	if !ok || p.TenantID != tenantID {
		return nil, nil
	}
	cp := *p
	return &cp, nil
}

func (f *fakePolicyRepo) Update(ctx context.Context, p *domain.JurisdictionPolicy) error {
	if f.err != nil {
		return f.err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.byID[p.ID]; !ok {
		return domain.ErrPolicyNotFound
	}
	cp := *p
	f.byID[p.ID] = &cp
	return nil
}

func (f *fakePolicyRepo) GetActiveByJurisdiction(ctx context.Context, tenantID, jurisdictionCode string) (*domain.JurisdictionPolicy, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.byID {
		if p.TenantID == tenantID && p.JurisdictionCode == jurisdictionCode && p.Status == domain.StatusActive {
			cp := *p
			return &cp, nil
		}
	}
	return nil, nil
}

func (f *fakePolicyRepo) ListByTenant(ctx context.Context, tenantID, jurisdictionCode, status string, limit int, cursor string) ([]domain.JurisdictionPolicy, string, error) {
	if f.err != nil {
		return nil, "", f.err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []domain.JurisdictionPolicy
	for _, p := range f.byID {
		if p.TenantID != tenantID {
			continue
		}
		if jurisdictionCode != "" && p.JurisdictionCode != jurisdictionCode {
			continue
		}
		if status != "" && p.Status != status {
			continue
		}
		out = append(out, *p)
	}
	return out, "", nil
}

type fakeOutboxRepo struct {
	mu      sync.Mutex
	entries []*outbox.Outbox
	err     error
}

func (f *fakeOutboxRepo) Create(ctx context.Context, msg *outbox.Outbox) error {
	if f.err != nil {
		return f.err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.entries = append(f.entries, msg)
	return nil
}
func (f *fakeOutboxRepo) GetPending(ctx context.Context, limit int) ([]outbox.Outbox, error) {
	return nil, nil
}
func (f *fakeOutboxRepo) MarkProcessed(ctx context.Context, id string) error { return nil }

type fakeTxManager struct{}

func (fakeTxManager) WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	return fn(ctx)
}

func validCategoryMap() domain.CategoryMap {
	return domain.CategoryMap{
		"TELECOM_USAGE": domain.CategoryRule{Components: []domain.TaxComponent{{Name: "excise", RateBps: 300}}},
	}
}

func newUsecase() (JurisdictionUsecase, *fakePolicyRepo, *fakeOutboxRepo) {
	repo := newFakePolicyRepo()
	ob := &fakeOutboxRepo{}
	uc := NewJurisdictionUsecase(repo, ob, fakeTxManager{})
	return uc, repo, ob
}

// ─── Tests ──────────────────────────────────────────────────────────────────

func TestCreatePolicy_HappyPath(t *testing.T) {
	uc, repo, _ := newUsecase()
	p, err := uc.CreatePolicy(context.Background(), "t1", "b1", "US-CA", "US", domain.ProviderLocalTable, "v1", "USD", validCategoryMap())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if p.Status != domain.StatusDraft {
		t.Errorf("expected DRAFT, got %s", p.Status)
	}
	stored, _ := repo.GetByID(context.Background(), "t1", p.ID)
	if stored == nil {
		t.Fatalf("expected policy persisted")
	}
}

func TestCreatePolicy_ValidationFailure(t *testing.T) {
	uc, _, _ := newUsecase()
	_, err := uc.CreatePolicy(context.Background(), "t1", "b1", "US-CA", "US", "BOGUS", "v1", "USD", validCategoryMap())
	if !errors.Is(err, domain.ErrInvalidProvider) {
		t.Fatalf("expected ErrInvalidProvider, got %v", err)
	}
}

func TestUpdatePolicy_HappyPath(t *testing.T) {
	uc, _, _ := newUsecase()
	p, _ := uc.CreatePolicy(context.Background(), "t1", "b1", "US-CA", "US", domain.ProviderLocalTable, "v1", "USD", validCategoryMap())

	updated, err := uc.UpdatePolicy(context.Background(), "t1", p.ID, "", "v2", "", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if updated.PolicyVersion != "v2" {
		t.Errorf("expected updated version v2, got %s", updated.PolicyVersion)
	}
}

func TestUpdatePolicy_NotFound(t *testing.T) {
	uc, _, _ := newUsecase()
	_, err := uc.UpdatePolicy(context.Background(), "t1", "nonexistent", "", "v2", "", nil)
	if !errors.Is(err, domain.ErrPolicyNotFound) {
		t.Fatalf("expected ErrPolicyNotFound, got %v", err)
	}
}

func TestUpdatePolicy_CannotEditActive(t *testing.T) {
	uc, _, _ := newUsecase()
	p, _ := uc.CreatePolicy(context.Background(), "t1", "b1", "US-CA", "US", domain.ProviderLocalTable, "v1", "USD", validCategoryMap())
	_, err := uc.ActivatePolicy(context.Background(), "t1", p.ID)
	if err != nil {
		t.Fatalf("setup activation failed: %v", err)
	}

	_, err = uc.UpdatePolicy(context.Background(), "t1", p.ID, "", "v3", "", nil)
	if !errors.Is(err, domain.ErrPolicyNotEditable) {
		t.Fatalf("expected ErrPolicyNotEditable, got %v", err)
	}
}

func TestActivatePolicy_HappyPath(t *testing.T) {
	uc, _, ob := newUsecase()
	p, _ := uc.CreatePolicy(context.Background(), "t1", "b1", "US-CA", "US", domain.ProviderLocalTable, "v1", "USD", validCategoryMap())

	activated, err := uc.ActivatePolicy(context.Background(), "t1", p.ID)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if activated.Status != domain.StatusActive {
		t.Errorf("expected ACTIVE, got %s", activated.Status)
	}
	if len(ob.entries) != 1 {
		t.Fatalf("expected 1 outbox entry, got %d", len(ob.entries))
	}
	if ob.entries[0].EventType != "tax.jurisdiction_policy.activated.v1" {
		t.Errorf("unexpected event type: %s", ob.entries[0].EventType)
	}
}

func TestActivatePolicy_SupersedesPriorActiveForSameJurisdiction(t *testing.T) {
	uc, repo, _ := newUsecase()

	p1, _ := uc.CreatePolicy(context.Background(), "t1", "b1", "US-CA", "US", domain.ProviderLocalTable, "v1", "USD", validCategoryMap())
	if _, err := uc.ActivatePolicy(context.Background(), "t1", p1.ID); err != nil {
		t.Fatalf("setup: %v", err)
	}

	p2, _ := uc.CreatePolicy(context.Background(), "t1", "b1", "US-CA", "US", domain.ProviderLocalTable, "v2", "USD", validCategoryMap())
	activated2, err := uc.ActivatePolicy(context.Background(), "t1", p2.ID)
	if err != nil {
		t.Fatalf("unexpected error activating p2: %v", err)
	}
	if activated2.Status != domain.StatusActive {
		t.Errorf("expected p2 ACTIVE, got %s", activated2.Status)
	}

	stored1, _ := repo.GetByID(context.Background(), "t1", p1.ID)
	if stored1.Status != domain.StatusSuperseded {
		t.Errorf("expected p1 to be SUPERSEDED after p2 activation, got %s", stored1.Status)
	}

	// Only one ACTIVE policy should resolve for the jurisdiction now (P0-3
	// single source of truth per jurisdiction).
	active, err := repo.GetActiveByJurisdiction(context.Background(), "t1", "US-CA")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if active == nil || active.ID != p2.ID {
		t.Errorf("expected p2 to be the sole active policy, got %+v", active)
	}
}

func TestActivatePolicy_DifferentJurisdictionsDoNotInterfere(t *testing.T) {
	uc, repo, _ := newUsecase()

	pCA, _ := uc.CreatePolicy(context.Background(), "t1", "b1", "US-CA", "US", domain.ProviderLocalTable, "v1", "USD", validCategoryMap())
	if _, err := uc.ActivatePolicy(context.Background(), "t1", pCA.ID); err != nil {
		t.Fatalf("setup: %v", err)
	}

	pNY, _ := uc.CreatePolicy(context.Background(), "t1", "b1", "US-NY", "US", domain.ProviderLocalTable, "v1", "USD", validCategoryMap())
	if _, err := uc.ActivatePolicy(context.Background(), "t1", pNY.ID); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	storedCA, _ := repo.GetByID(context.Background(), "t1", pCA.ID)
	if storedCA.Status != domain.StatusActive {
		t.Errorf("expected US-CA policy to remain ACTIVE (different jurisdiction from US-NY), got %s", storedCA.Status)
	}
}

func TestActivatePolicy_NotFound(t *testing.T) {
	uc, _, _ := newUsecase()
	_, err := uc.ActivatePolicy(context.Background(), "t1", "nonexistent")
	if !errors.Is(err, domain.ErrPolicyNotFound) {
		t.Fatalf("expected ErrPolicyNotFound, got %v", err)
	}
}

func TestActivatePolicy_AlreadyActiveFails(t *testing.T) {
	uc, _, _ := newUsecase()
	p, _ := uc.CreatePolicy(context.Background(), "t1", "b1", "US-CA", "US", domain.ProviderLocalTable, "v1", "USD", validCategoryMap())
	if _, err := uc.ActivatePolicy(context.Background(), "t1", p.ID); err != nil {
		t.Fatalf("setup: %v", err)
	}
	_, err := uc.ActivatePolicy(context.Background(), "t1", p.ID)
	if !errors.Is(err, domain.ErrInvalidPolicyState) {
		t.Fatalf("expected ErrInvalidPolicyState, got %v", err)
	}
}

func TestSupersedePolicy_HappyPath(t *testing.T) {
	uc, repo, _ := newUsecase()
	p, _ := uc.CreatePolicy(context.Background(), "t1", "b1", "US-CA", "US", domain.ProviderLocalTable, "v1", "USD", validCategoryMap())
	if _, err := uc.ActivatePolicy(context.Background(), "t1", p.ID); err != nil {
		t.Fatalf("setup: %v", err)
	}

	if err := uc.SupersedePolicy(context.Background(), "t1", p.ID); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	stored, _ := repo.GetByID(context.Background(), "t1", p.ID)
	if stored.Status != domain.StatusSuperseded {
		t.Errorf("expected SUPERSEDED, got %s", stored.Status)
	}
}

func TestSupersedePolicy_NotFound(t *testing.T) {
	uc, _, _ := newUsecase()
	err := uc.SupersedePolicy(context.Background(), "t1", "nonexistent")
	if !errors.Is(err, domain.ErrPolicyNotFound) {
		t.Fatalf("expected ErrPolicyNotFound, got %v", err)
	}
}

func TestGetPolicy_NotFound(t *testing.T) {
	uc, _, _ := newUsecase()
	_, err := uc.GetPolicy(context.Background(), "t1", "nonexistent")
	if !errors.Is(err, domain.ErrPolicyNotFound) {
		t.Fatalf("expected ErrPolicyNotFound, got %v", err)
	}
}

func TestGetActivePolicy_NoneActiveReturnsNotFound(t *testing.T) {
	uc, _, _ := newUsecase()
	_, _ = uc.CreatePolicy(context.Background(), "t1", "b1", "US-CA", "US", domain.ProviderLocalTable, "v1", "USD", validCategoryMap()) // stays DRAFT

	_, err := uc.GetActivePolicy(context.Background(), "t1", "US-CA")
	if !errors.Is(err, domain.ErrPolicyNotFound) {
		t.Fatalf("expected ErrPolicyNotFound when no ACTIVE policy exists, got %v", err)
	}
}

// TestGetActivePolicy_UnknownJurisdictionCode covers resolution fallback:
// an unrecognized/unknown jurisdiction code has no policy at all and must
// surface ErrPolicyNotFound rather than silently defaulting.
func TestGetActivePolicy_UnknownJurisdictionCode(t *testing.T) {
	uc, _, _ := newUsecase()
	p, _ := uc.CreatePolicy(context.Background(), "t1", "b1", "US-CA", "US", domain.ProviderLocalTable, "v1", "USD", validCategoryMap())
	if _, err := uc.ActivatePolicy(context.Background(), "t1", p.ID); err != nil {
		t.Fatalf("setup: %v", err)
	}

	_, err := uc.GetActivePolicy(context.Background(), "t1", "ZZ-UNKNOWN")
	if !errors.Is(err, domain.ErrPolicyNotFound) {
		t.Fatalf("expected ErrPolicyNotFound for unknown jurisdiction, got %v", err)
	}
}

func TestGetActivePolicy_HappyPath(t *testing.T) {
	uc, _, _ := newUsecase()
	p, _ := uc.CreatePolicy(context.Background(), "t1", "b1", "US-CA", "US", domain.ProviderLocalTable, "v1", "USD", validCategoryMap())
	if _, err := uc.ActivatePolicy(context.Background(), "t1", p.ID); err != nil {
		t.Fatalf("setup: %v", err)
	}

	active, err := uc.GetActivePolicy(context.Background(), "t1", "US-CA")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if active.ID != p.ID {
		t.Errorf("expected active policy id %s, got %s", p.ID, active.ID)
	}
}

func TestListPolicies_FiltersCorrectly(t *testing.T) {
	uc, _, _ := newUsecase()
	_, _ = uc.CreatePolicy(context.Background(), "t1", "b1", "US-CA", "US", domain.ProviderLocalTable, "v1", "USD", validCategoryMap())
	_, _ = uc.CreatePolicy(context.Background(), "t1", "b1", "US-NY", "US", domain.ProviderLocalTable, "v1", "USD", validCategoryMap())
	_, _ = uc.CreatePolicy(context.Background(), "t2", "b1", "US-CA", "US", domain.ProviderLocalTable, "v1", "USD", validCategoryMap())

	list, _, err := uc.ListPolicies(context.Background(), "t1", "US-CA", "", 10, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("expected 1 policy for t1/US-CA, got %d", len(list))
	}
}

// TestMultiJurisdictionNexusConflict simulates a tenant operating across
// multiple jurisdictions simultaneously (nexus in more than one place) and
// verifies each jurisdiction resolves its own independent active policy
// without cross-contamination of rates/currency.
func TestMultiJurisdictionNexusConflict(t *testing.T) {
	uc, _, _ := newUsecase()

	usMap := domain.CategoryMap{"TELECOM_USAGE": domain.CategoryRule{Components: []domain.TaxComponent{{Name: "us_excise", RateBps: 300}}}}
	euMap := domain.CategoryMap{"TELECOM_USAGE": domain.CategoryRule{Components: []domain.TaxComponent{{Name: "eu_vat", RateBps: 2000}}}}

	pUS, err := uc.CreatePolicy(context.Background(), "t1", "b1", "US-CA", "US", domain.ProviderLocalTable, "v1", "USD", usMap)
	if err != nil {
		t.Fatalf("setup US: %v", err)
	}
	pEU, err := uc.CreatePolicy(context.Background(), "t1", "b1", "DE-BY", "DE", domain.ProviderLocalTable, "v1", "EUR", euMap)
	if err != nil {
		t.Fatalf("setup EU: %v", err)
	}
	if _, err := uc.ActivatePolicy(context.Background(), "t1", pUS.ID); err != nil {
		t.Fatalf("activate US: %v", err)
	}
	if _, err := uc.ActivatePolicy(context.Background(), "t1", pEU.ID); err != nil {
		t.Fatalf("activate EU: %v", err)
	}

	activeUS, err := uc.GetActivePolicy(context.Background(), "t1", "US-CA")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	activeEU, err := uc.GetActivePolicy(context.Background(), "t1", "DE-BY")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if activeUS.CurrencyCode != "USD" || activeEU.CurrencyCode != "EUR" {
		t.Errorf("expected independent currencies per jurisdiction, got US=%s EU=%s", activeUS.CurrencyCode, activeEU.CurrencyCode)
	}
	rule, _ := activeUS.TaxCategoryMap.Lookup("TELECOM_USAGE")
	if rule.Components[0].RateBps != 300 {
		t.Errorf("expected US rate untouched by EU policy, got %d", rule.Components[0].RateBps)
	}
	ruleEU, _ := activeEU.TaxCategoryMap.Lookup("TELECOM_USAGE")
	if ruleEU.Components[0].RateBps != 2000 {
		t.Errorf("expected EU rate untouched by US policy, got %d", ruleEU.Components[0].RateBps)
	}
}
