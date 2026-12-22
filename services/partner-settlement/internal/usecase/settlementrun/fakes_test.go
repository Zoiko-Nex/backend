package settlementrun

import (
	"context"
	"errors"
	"time"

	costlinedomain "zoikonex/partner-settlement/internal/domain/costline"
	domain "zoikonex/partner-settlement/internal/domain/settlementrun"
)

// fakeRunRepo is an in-memory stand-in for domain.SettlementRunRepository.
type fakeRunRepo struct {
	runs        map[string]*domain.SettlementRun
	createErr   error
	getErr      error
	updateErr   error
	listErr     error
	countErr    error
	createCalls int
	updateCalls int
}

func newFakeRunRepo() *fakeRunRepo {
	return &fakeRunRepo{runs: map[string]*domain.SettlementRun{}}
}

func (f *fakeRunRepo) Create(ctx context.Context, run *domain.SettlementRun) error {
	f.createCalls++
	if f.createErr != nil {
		return f.createErr
	}
	cp := *run
	f.runs[run.ID] = &cp
	return nil
}

func (f *fakeRunRepo) GetByID(ctx context.Context, tenantID, id string) (*domain.SettlementRun, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	run, ok := f.runs[id]
	if !ok || run.TenantID != tenantID {
		return nil, nil
	}
	cp := *run
	return &cp, nil
}

func (f *fakeRunRepo) Update(ctx context.Context, run *domain.SettlementRun) error {
	f.updateCalls++
	if f.updateErr != nil {
		return f.updateErr
	}
	if _, ok := f.runs[run.ID]; !ok {
		return errors.New("not found")
	}
	cp := *run
	f.runs[run.ID] = &cp
	return nil
}

func (f *fakeRunRepo) ListByTenant(ctx context.Context, tenantID, partnerID, status string, limit int, cursor string) ([]domain.SettlementRun, string, error) {
	if f.listErr != nil {
		return nil, "", f.listErr
	}
	var out []domain.SettlementRun
	for _, run := range f.runs {
		if run.TenantID == tenantID {
			out = append(out, *run)
		}
	}
	return out, "", nil
}

func (f *fakeRunRepo) ListByPartner(ctx context.Context, tenantID, partnerID string, limit int) ([]domain.SettlementRun, error) {
	var out []domain.SettlementRun
	for _, run := range f.runs {
		if run.TenantID == tenantID && run.PartnerID == partnerID {
			out = append(out, *run)
		}
	}
	return out, nil
}

func (f *fakeRunRepo) CountByStatus(ctx context.Context, tenantID string) (map[string]int, error) {
	if f.countErr != nil {
		return nil, f.countErr
	}
	out := map[string]int{}
	for _, run := range f.runs {
		if run.TenantID == tenantID {
			out[run.Status]++
		}
	}
	return out, nil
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

// fakeCostLineRepo is an in-memory stand-in for costlinedomain.PartnerCostLineRepository.
// The settlement run usecase only depends on this interface via injection; none
// of its exported methods currently call it directly, but it is a required
// constructor dependency.
type fakeCostLineRepo struct {
	runSummary costlinedomain.RunSummary
	lines      map[string]*costlinedomain.PartnerCostLine
}

func newFakeCostLineRepo() *fakeCostLineRepo {
	return &fakeCostLineRepo{lines: map[string]*costlinedomain.PartnerCostLine{}}
}

func (f *fakeCostLineRepo) Create(ctx context.Context, cl *costlinedomain.PartnerCostLine) error {
	f.lines[cl.ID] = cl
	return nil
}

func (f *fakeCostLineRepo) GetByID(ctx context.Context, tenantID, id string) (*costlinedomain.PartnerCostLine, error) {
	cl, ok := f.lines[id]
	if !ok {
		return nil, nil
	}
	return cl, nil
}

func (f *fakeCostLineRepo) Update(ctx context.Context, cl *costlinedomain.PartnerCostLine) error {
	f.lines[cl.ID] = cl
	return nil
}

func (f *fakeCostLineRepo) ListByTenant(ctx context.Context, tenantID, partnerID, settlementType, status string, limit int, cursor string) ([]costlinedomain.PartnerCostLine, string, error) {
	return nil, "", nil
}

func (f *fakeCostLineRepo) ListByPartner(ctx context.Context, tenantID, partnerID string, limit int) ([]costlinedomain.PartnerCostLine, error) {
	return nil, nil
}

func (f *fakeCostLineRepo) SumByPartner(ctx context.Context, tenantID, partnerID, currencyCode string) (int64, error) {
	return 0, nil
}

func (f *fakeCostLineRepo) SumBySettlementType(ctx context.Context, tenantID, currencyCode string) (map[string]int64, error) {
	return nil, nil
}

// fakeTxManager runs the given function inline, with no real transaction semantics.
type fakeTxManager struct{}

func (f *fakeTxManager) WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	return fn(ctx)
}

func (f *fakeCostLineRepo) SummariseRun(ctx context.Context, tenantID, partnerID, currencyCode string, from, to time.Time) (costlinedomain.RunSummary, error) {
	return f.runSummary, nil
}
