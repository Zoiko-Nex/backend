package reconciliation

import (
	"context"

	domain "zoikonex/revenue-assurance/internal/domain/reconciliation"
)

// fakeRunRepo is an in-memory stand-in for domain.ReconciliationRunRepository.
type fakeRunRepo struct {
	runs map[string]*domain.ReconciliationRun

	createErr error
	getErr    error
	updateErr error

	statusCounts map[string]int
	countErr     error
}

func newFakeRunRepo() *fakeRunRepo {
	return &fakeRunRepo{runs: map[string]*domain.ReconciliationRun{}}
}

func (f *fakeRunRepo) Create(ctx context.Context, run *domain.ReconciliationRun) error {
	if f.createErr != nil {
		return f.createErr
	}
	cp := *run
	f.runs[run.ID] = &cp
	return nil
}

func (f *fakeRunRepo) GetByID(ctx context.Context, tenantID, id string) (*domain.ReconciliationRun, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	r, ok := f.runs[id]
	if !ok || r.TenantID != tenantID {
		return nil, nil
	}
	cp := *r
	return &cp, nil
}

func (f *fakeRunRepo) Update(ctx context.Context, run *domain.ReconciliationRun) error {
	if f.updateErr != nil {
		return f.updateErr
	}
	if _, ok := f.runs[run.ID]; !ok {
		return domain.ErrRunNotFound
	}
	cp := *run
	f.runs[run.ID] = &cp
	return nil
}

func (f *fakeRunRepo) ListByTenant(ctx context.Context, tenantID, status, runType string, limit int, cursor string) ([]domain.ReconciliationRun, string, error) {
	var out []domain.ReconciliationRun
	for _, r := range f.runs {
		if r.TenantID == tenantID {
			out = append(out, *r)
		}
	}
	return out, "", nil
}

func (f *fakeRunRepo) CountByStatus(ctx context.Context, tenantID string) (map[string]int, error) {
	if f.countErr != nil {
		return nil, f.countErr
	}
	return f.statusCounts, nil
}

// fakeOutboxRepo is an in-memory stand-in for domain.OutboxRepository.
type fakeOutboxRepo struct {
	messages  []*domain.Outbox
	createErr error
}

func (f *fakeOutboxRepo) Create(ctx context.Context, msg *domain.Outbox) error {
	if f.createErr != nil {
		return f.createErr
	}
	f.messages = append(f.messages, msg)
	return nil
}

func (f *fakeOutboxRepo) GetPending(ctx context.Context, limit int) ([]domain.Outbox, error) {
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
