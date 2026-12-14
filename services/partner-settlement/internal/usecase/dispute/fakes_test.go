package dispute

import (
	"context"
	"errors"

	domain "zoikonex/partner-settlement/internal/domain/dispute"
	srun "zoikonex/partner-settlement/internal/domain/settlementrun"
)

// fakeDisputeRepo is an in-memory stand-in for domain.SettlementDisputeRepository.
type fakeDisputeRepo struct {
	disputes       map[string]*domain.SettlementDispute
	createErr      error
	getErr         error
	updateErr      error
	listErr        error
	listByRunErr   error
	countErr       error
	createCalls    int
	updateCalls    int
}

func newFakeDisputeRepo() *fakeDisputeRepo {
	return &fakeDisputeRepo{disputes: map[string]*domain.SettlementDispute{}}
}

func (f *fakeDisputeRepo) Create(ctx context.Context, d *domain.SettlementDispute) error {
	f.createCalls++
	if f.createErr != nil {
		return f.createErr
	}
	cp := *d
	f.disputes[d.ID] = &cp
	return nil
}

func (f *fakeDisputeRepo) GetByID(ctx context.Context, tenantID, id string) (*domain.SettlementDispute, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	d, ok := f.disputes[id]
	if !ok || d.TenantID != tenantID {
		return nil, nil
	}
	cp := *d
	return &cp, nil
}

func (f *fakeDisputeRepo) Update(ctx context.Context, d *domain.SettlementDispute) error {
	f.updateCalls++
	if f.updateErr != nil {
		return f.updateErr
	}
	if _, ok := f.disputes[d.ID]; !ok {
		return errors.New("not found")
	}
	cp := *d
	f.disputes[d.ID] = &cp
	return nil
}

func (f *fakeDisputeRepo) ListByTenant(ctx context.Context, tenantID, status string, limit int, cursor string) ([]domain.SettlementDispute, string, error) {
	if f.listErr != nil {
		return nil, "", f.listErr
	}
	var out []domain.SettlementDispute
	for _, d := range f.disputes {
		if d.TenantID == tenantID {
			out = append(out, *d)
		}
	}
	return out, "", nil
}

func (f *fakeDisputeRepo) ListByRun(ctx context.Context, tenantID, runID string, limit int) ([]domain.SettlementDispute, error) {
	if f.listByRunErr != nil {
		return nil, f.listByRunErr
	}
	var out []domain.SettlementDispute
	for _, d := range f.disputes {
		if d.RunID == runID && d.TenantID == tenantID {
			out = append(out, *d)
		}
	}
	return out, nil
}

func (f *fakeDisputeRepo) CountByStatus(ctx context.Context, tenantID string) (map[string]int, error) {
	if f.countErr != nil {
		return nil, f.countErr
	}
	out := map[string]int{}
	for _, d := range f.disputes {
		if d.TenantID == tenantID {
			out[d.Status]++
		}
	}
	return out, nil
}

// fakeOutboxRepo is an in-memory stand-in for srun.OutboxRepository.
type fakeOutboxRepo struct {
	messages  []*srun.Outbox
	createErr error
}

func (f *fakeOutboxRepo) Create(ctx context.Context, msg *srun.Outbox) error {
	if f.createErr != nil {
		return f.createErr
	}
	f.messages = append(f.messages, msg)
	return nil
}

func (f *fakeOutboxRepo) GetPending(ctx context.Context, limit int) ([]srun.Outbox, error) {
	return nil, nil
}

func (f *fakeOutboxRepo) MarkProcessed(ctx context.Context, id string) error {
	return nil
}

// fakeTxManager runs the given function inline, with no real transaction semantics.
type fakeTxManager struct{}

func (f *fakeTxManager) WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	return fn(ctx)
}
