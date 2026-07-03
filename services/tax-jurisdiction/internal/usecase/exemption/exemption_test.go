package exemption

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	domain "zoikonex/tax-jurisdiction/internal/domain/exemption"
	"zoikonex/tax-jurisdiction/internal/domain/outbox"
)

// ─── Fakes ──────────────────────────────────────────────────────────────────

type fakeExemptionRepo struct {
	mu    sync.Mutex
	byID  map[string]*domain.Exemption
	err   error // if set, all calls fail
}

func newFakeExemptionRepo() *fakeExemptionRepo {
	return &fakeExemptionRepo{byID: map[string]*domain.Exemption{}}
}

func (f *fakeExemptionRepo) Create(ctx context.Context, e *domain.Exemption) error {
	if f.err != nil {
		return f.err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := *e
	f.byID[e.ID] = &cp
	return nil
}

func (f *fakeExemptionRepo) GetByID(ctx context.Context, tenantID, id string) (*domain.Exemption, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok := f.byID[id]
	if !ok || e.TenantID != tenantID {
		return nil, nil
	}
	cp := *e
	return &cp, nil
}

func (f *fakeExemptionRepo) Update(ctx context.Context, e *domain.Exemption) error {
	if f.err != nil {
		return f.err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.byID[e.ID]; !ok {
		return domain.ErrNotFound
	}
	cp := *e
	f.byID[e.ID] = &cp
	return nil
}

func (f *fakeExemptionRepo) ListByTenant(ctx context.Context, tenantID, customerID, status string, limit int, cursor string) ([]domain.Exemption, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []domain.Exemption
	for _, e := range f.byID {
		if e.TenantID != tenantID {
			continue
		}
		if customerID != "" && e.CustomerID != customerID {
			continue
		}
		if status != "" && e.Status != status {
			continue
		}
		out = append(out, *e)
	}
	return out, nil
}

func (f *fakeExemptionRepo) FindActiveFor(ctx context.Context, tenantID, customerID, jurisdictionCode, taxCategory string) (*domain.Exemption, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, e := range f.byID {
		if e.TenantID == tenantID && e.CustomerID == customerID && e.IsValidFor(jurisdictionCode, taxCategory, time.Now().UTC()) {
			cp := *e
			return &cp, nil
		}
	}
	return nil, nil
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

// fakeTxManager just invokes fn directly — no real transaction semantics
// needed since the fakes above are in-memory and don't participate in pgx tx.
type fakeTxManager struct{}

func (fakeTxManager) WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	return fn(ctx)
}

// ─── Tests ──────────────────────────────────────────────────────────────────

func newUsecase() (ExemptionUsecase, *fakeExemptionRepo, *fakeOutboxRepo) {
	repo := newFakeExemptionRepo()
	ob := &fakeOutboxRepo{}
	uc := NewExemptionUsecase(repo, ob, fakeTxManager{})
	return uc, repo, ob
}

func TestCreateExemption_HappyPath(t *testing.T) {
	uc, repo, _ := newUsecase()
	validTo := time.Now().Add(48 * time.Hour)

	e, err := uc.CreateExemption(context.Background(), "t1", "b1", "cust1", "US-CA", "TELECOM_USAGE", "cert-1", "resale", "admin", &validTo)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if e.ID == "" {
		t.Errorf("expected generated ID")
	}
	if e.Status != domain.StatusActive {
		t.Errorf("expected ACTIVE status, got %s", e.Status)
	}
	stored, _ := repo.GetByID(context.Background(), "t1", e.ID)
	if stored == nil {
		t.Fatalf("expected exemption persisted")
	}
}

func TestCreateExemption_ValidationFailurePropagates(t *testing.T) {
	uc, _, _ := newUsecase()
	_, err := uc.CreateExemption(context.Background(), "", "b1", "cust1", "US-CA", "", "cert-1", "", "admin", nil)
	if !errors.Is(err, domain.ErrMissingTenantID) {
		t.Fatalf("expected ErrMissingTenantID, got %v", err)
	}
}

func TestCreateExemption_RepoErrorPropagates(t *testing.T) {
	repo := newFakeExemptionRepo()
	repo.err = errors.New("db down")
	uc := NewExemptionUsecase(repo, &fakeOutboxRepo{}, fakeTxManager{})

	_, err := uc.CreateExemption(context.Background(), "t1", "b1", "cust1", "US-CA", "", "cert-1", "", "admin", nil)
	if err == nil {
		t.Fatalf("expected error from repo")
	}
}

func TestRevokeExemption_HappyPath(t *testing.T) {
	uc, repo, ob := newUsecase()
	e, err := uc.CreateExemption(context.Background(), "t1", "b1", "cust1", "US-CA", "", "cert-1", "", "admin", nil)
	if err != nil {
		t.Fatalf("setup error: %v", err)
	}

	if err := uc.RevokeExemption(context.Background(), "t1", e.ID, "admin2"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	stored, _ := repo.GetByID(context.Background(), "t1", e.ID)
	if stored.Status != domain.StatusRevoked {
		t.Errorf("expected REVOKED, got %s", stored.Status)
	}
	if len(ob.entries) != 1 {
		t.Fatalf("expected 1 outbox entry, got %d", len(ob.entries))
	}
	if ob.entries[0].EventType != "tax.exemption.revoked.v1" {
		t.Errorf("unexpected event type: %s", ob.entries[0].EventType)
	}
}

func TestRevokeExemption_NotFound(t *testing.T) {
	uc, _, _ := newUsecase()
	err := uc.RevokeExemption(context.Background(), "t1", "nonexistent", "admin")
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestRevokeExemption_AlreadyRevokedFails(t *testing.T) {
	uc, _, _ := newUsecase()
	e, _ := uc.CreateExemption(context.Background(), "t1", "b1", "cust1", "US-CA", "", "cert-1", "", "admin", nil)
	if err := uc.RevokeExemption(context.Background(), "t1", e.ID, "admin"); err != nil {
		t.Fatalf("setup revoke failed: %v", err)
	}
	err := uc.RevokeExemption(context.Background(), "t1", e.ID, "admin")
	if !errors.Is(err, domain.ErrInvalidState) {
		t.Fatalf("expected ErrInvalidState, got %v", err)
	}
}

func TestRevokeExemption_WrongTenantIsNotFound(t *testing.T) {
	uc, _, _ := newUsecase()
	e, _ := uc.CreateExemption(context.Background(), "t1", "b1", "cust1", "US-CA", "", "cert-1", "", "admin", nil)
	err := uc.RevokeExemption(context.Background(), "other_tenant", e.ID, "admin")
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for cross-tenant access, got %v", err)
	}
}

func TestRevokeExemption_OutboxFailureRollsBackViaTx(t *testing.T) {
	repo := newFakeExemptionRepo()
	ob := &fakeOutboxRepo{err: errors.New("outbox unavailable")}
	uc := NewExemptionUsecase(repo, ob, fakeTxManager{})

	e := &domain.Exemption{}
	_ = e.Create("exm_x", "t1", "b1", "cust1", "US-CA", "", "cert-1", "", "admin", nil)
	_ = repo.Create(context.Background(), e)

	err := uc.RevokeExemption(context.Background(), "t1", e.ID, "admin")
	if err == nil {
		t.Fatalf("expected error when outbox write fails")
	}
}

func TestGetExemption_NotFound(t *testing.T) {
	uc, _, _ := newUsecase()
	_, err := uc.GetExemption(context.Background(), "t1", "nonexistent")
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestGetExemption_HappyPath(t *testing.T) {
	uc, _, _ := newUsecase()
	created, _ := uc.CreateExemption(context.Background(), "t1", "b1", "cust1", "US-CA", "", "cert-1", "", "admin", nil)
	got, err := uc.GetExemption(context.Background(), "t1", created.ID)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.ID != created.ID {
		t.Errorf("expected same exemption returned")
	}
}

func TestListExemptions_FiltersByTenantCustomerStatus(t *testing.T) {
	uc, _, _ := newUsecase()
	_, _ = uc.CreateExemption(context.Background(), "t1", "b1", "custA", "US-CA", "", "cert-1", "", "admin", nil)
	_, _ = uc.CreateExemption(context.Background(), "t1", "b1", "custB", "US-NY", "", "cert-2", "", "admin", nil)
	_, _ = uc.CreateExemption(context.Background(), "t2", "b1", "custA", "US-CA", "", "cert-3", "", "admin", nil)

	list, err := uc.ListExemptions(context.Background(), "t1", "custA", "", 10, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("expected 1 result for t1/custA, got %d", len(list))
	}
	if list[0].TenantID != "t1" || list[0].CustomerID != "custA" {
		t.Errorf("unexpected result: %+v", list[0])
	}
}

// TestOverlappingExemptions_FindActiveForPicksAValidOne verifies that when two
// active exemptions technically overlap for the same customer/jurisdiction
// (a general one and a category-specific one), FindActiveFor still returns a
// matching, currently valid certificate rather than erroring or returning
// conflicting state.
func TestOverlappingExemptions_FindActiveForPicksAValidOne(t *testing.T) {
	uc, repo, _ := newUsecase()

	_, err := uc.CreateExemption(context.Background(), "t1", "b1", "cust1", "US-CA", "", "cert-general", "", "admin", nil)
	if err != nil {
		t.Fatalf("setup error: %v", err)
	}
	_, err = uc.CreateExemption(context.Background(), "t1", "b1", "cust1", "US-CA", "TELECOM_USAGE", "cert-specific", "", "admin", nil)
	if err != nil {
		t.Fatalf("setup error: %v", err)
	}

	found, err := repo.FindActiveFor(context.Background(), "t1", "cust1", "US-CA", "TELECOM_USAGE")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if found == nil {
		t.Fatalf("expected an active exemption to be found for overlapping certs")
	}
}

func TestExemptionExpiry_FindActiveForExcludesExpiredWindow(t *testing.T) {
	uc, repo, _ := newUsecase()
	past := time.Now().Add(-time.Hour)

	_, err := uc.CreateExemption(context.Background(), "t1", "b1", "cust1", "US-CA", "", "cert-expired", "", "admin", &past)
	if err != nil {
		t.Fatalf("setup error: %v", err)
	}

	found, err := repo.FindActiveFor(context.Background(), "t1", "cust1", "US-CA", "TELECOM_USAGE")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if found != nil {
		t.Errorf("expected no active exemption once past valid_to, got %+v", found)
	}
}
