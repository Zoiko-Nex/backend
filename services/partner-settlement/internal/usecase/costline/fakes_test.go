package costline

import (
	"context"
	"errors"
	"time"

	domain "zoikonex/partner-settlement/internal/domain/costline"
	srun "zoikonex/partner-settlement/internal/domain/settlementrun"
)

// fakeCostLineRepo is an in-memory stand-in for domain.PartnerCostLineRepository.
type fakeCostLineRepo struct {
	runSummary   domain.RunSummary
	lines        map[string]*domain.PartnerCostLine
	createErr    error
	getErr       error
	updateErr    error
	listErr      error
	sumErr       error
	sumByTypeErr error
	createCalls  int
	updateCalls  int
}

func newFakeCostLineRepo() *fakeCostLineRepo {
	return &fakeCostLineRepo{lines: map[string]*domain.PartnerCostLine{}}
}

func (f *fakeCostLineRepo) Create(ctx context.Context, cl *domain.PartnerCostLine) error {
	f.createCalls++
	if f.createErr != nil {
		return f.createErr
	}
	cp := *cl
	f.lines[cl.ID] = &cp
	return nil
}

func (f *fakeCostLineRepo) GetByID(ctx context.Context, tenantID, id string) (*domain.PartnerCostLine, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	cl, ok := f.lines[id]
	if !ok || cl.TenantID != tenantID {
		return nil, nil
	}
	cp := *cl
	return &cp, nil
}

func (f *fakeCostLineRepo) Update(ctx context.Context, cl *domain.PartnerCostLine) error {
	f.updateCalls++
	if f.updateErr != nil {
		return f.updateErr
	}
	if _, ok := f.lines[cl.ID]; !ok {
		return errors.New("not found")
	}
	cp := *cl
	f.lines[cl.ID] = &cp
	return nil
}

func (f *fakeCostLineRepo) ListByTenant(ctx context.Context, tenantID, partnerID, settlementType, status string, limit int, cursor string) ([]domain.PartnerCostLine, string, error) {
	if f.listErr != nil {
		return nil, "", f.listErr
	}
	var out []domain.PartnerCostLine
	for _, cl := range f.lines {
		if cl.TenantID == tenantID {
			out = append(out, *cl)
		}
	}
	return out, "", nil
}

func (f *fakeCostLineRepo) ListByPartner(ctx context.Context, tenantID, partnerID string, limit int) ([]domain.PartnerCostLine, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	var out []domain.PartnerCostLine
	for _, cl := range f.lines {
		if cl.TenantID == tenantID && cl.PartnerID == partnerID {
			out = append(out, *cl)
		}
	}
	return out, nil
}

func (f *fakeCostLineRepo) SumByPartner(ctx context.Context, tenantID, partnerID, currencyCode string) (int64, error) {
	if f.sumErr != nil {
		return 0, f.sumErr
	}
	var total int64
	for _, cl := range f.lines {
		if cl.TenantID == tenantID && cl.PartnerID == partnerID && cl.CurrencyCode == currencyCode {
			total += cl.CostAmountMinorUnits
		}
	}
	return total, nil
}

func (f *fakeCostLineRepo) SumBySettlementType(ctx context.Context, tenantID, currencyCode string) (map[string]int64, error) {
	if f.sumByTypeErr != nil {
		return nil, f.sumByTypeErr
	}
	out := map[string]int64{}
	for _, cl := range f.lines {
		if cl.TenantID == tenantID && cl.CurrencyCode == currencyCode {
			out[cl.SettlementType] += cl.CostAmountMinorUnits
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

func (f *fakeCostLineRepo) SummariseRun(ctx context.Context, tenantID, partnerID, currencyCode string, from, to time.Time) (domain.RunSummary, error) {
	return f.runSummary, nil
}
