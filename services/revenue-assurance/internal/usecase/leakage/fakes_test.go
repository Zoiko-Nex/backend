package leakage

import (
	"context"

	domain "zoikonex/revenue-assurance/internal/domain/leakage"
	recon "zoikonex/revenue-assurance/internal/domain/reconciliation"
)

// fakeCaseRepo is an in-memory stand-in for domain.LeakageCaseRepository.
type fakeCaseRepo struct {
	cases map[string]*domain.LeakageCase

	createErr error
	getErr    error
	updateErr error

	updateCalls int

	severityCounts map[string]int
	statusCounts   map[string]int
	countErr       error
}

func newFakeCaseRepo() *fakeCaseRepo {
	return &fakeCaseRepo{cases: map[string]*domain.LeakageCase{}}
}

func (f *fakeCaseRepo) Create(ctx context.Context, lc *domain.LeakageCase) error {
	if f.createErr != nil {
		return f.createErr
	}
	cp := *lc
	f.cases[lc.ID] = &cp
	return nil
}

func (f *fakeCaseRepo) GetByID(ctx context.Context, tenantID, id string) (*domain.LeakageCase, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	lc, ok := f.cases[id]
	if !ok || lc.TenantID != tenantID {
		return nil, nil
	}
	cp := *lc
	return &cp, nil
}

func (f *fakeCaseRepo) Update(ctx context.Context, lc *domain.LeakageCase) error {
	f.updateCalls++
	if f.updateErr != nil {
		return f.updateErr
	}
	if _, ok := f.cases[lc.ID]; !ok {
		return domain.ErrCaseNotFound
	}
	cp := *lc
	f.cases[lc.ID] = &cp
	return nil
}

func (f *fakeCaseRepo) ListByTenant(ctx context.Context, tenantID, status, leakageType, severity string, limit int, cursor string) ([]domain.LeakageCase, string, error) {
	var out []domain.LeakageCase
	for _, lc := range f.cases {
		if lc.TenantID == tenantID {
			out = append(out, *lc)
		}
	}
	return out, "", nil
}

func (f *fakeCaseRepo) ListByRun(ctx context.Context, tenantID, runID string, limit int) ([]domain.LeakageCase, error) {
	var out []domain.LeakageCase
	for _, lc := range f.cases {
		if lc.RunID == runID && lc.TenantID == tenantID {
			out = append(out, *lc)
		}
	}
	return out, nil
}

func (f *fakeCaseRepo) CountBySeverity(ctx context.Context, tenantID string) (map[string]int, error) {
	if f.countErr != nil {
		return nil, f.countErr
	}
	return f.severityCounts, nil
}

func (f *fakeCaseRepo) CountByStatus(ctx context.Context, tenantID string) (map[string]int, error) {
	if f.countErr != nil {
		return nil, f.countErr
	}
	return f.statusCounts, nil
}

func (f *fakeCaseRepo) SumLeakageByType(ctx context.Context, tenantID, currencyCode string) (map[string]int64, error) {
	return nil, nil
}

// fakeOutboxRepo is an in-memory stand-in for recon.OutboxRepository.
type fakeOutboxRepo struct {
	messages  []*recon.Outbox
	createErr error
}

func (f *fakeOutboxRepo) Create(ctx context.Context, msg *recon.Outbox) error {
	if f.createErr != nil {
		return f.createErr
	}
	f.messages = append(f.messages, msg)
	return nil
}

func (f *fakeOutboxRepo) GetPending(ctx context.Context, limit int) ([]recon.Outbox, error) {
	return nil, nil
}

func (f *fakeOutboxRepo) MarkProcessed(ctx context.Context, id string) error {
	return nil
}

// fakeTxManager runs the given function inline, with no real transaction semantics.
type fakeTxManager struct {
	beginErr error
}

func (f *fakeTxManager) WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	if f.beginErr != nil {
		return f.beginErr
	}
	return fn(ctx)
}
