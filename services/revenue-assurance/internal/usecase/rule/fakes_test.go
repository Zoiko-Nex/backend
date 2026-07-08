package rule

import (
	"context"

	domain "zoikonex/revenue-assurance/internal/domain/rule"
	recon "zoikonex/revenue-assurance/internal/domain/reconciliation"
)

// fakeRuleRepo is an in-memory stand-in for domain.AssuranceRuleRepository.
type fakeRuleRepo struct {
	rules map[string]*domain.AssuranceRule

	createErr error
	getErr    error
	updateErr error

	updateCalls int
}

func newFakeRuleRepo() *fakeRuleRepo {
	return &fakeRuleRepo{rules: map[string]*domain.AssuranceRule{}}
}

func (f *fakeRuleRepo) Create(ctx context.Context, rule *domain.AssuranceRule) error {
	if f.createErr != nil {
		return f.createErr
	}
	cp := *rule
	f.rules[rule.ID] = &cp
	return nil
}

func (f *fakeRuleRepo) GetByID(ctx context.Context, tenantID, id string) (*domain.AssuranceRule, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	r, ok := f.rules[id]
	if !ok || r.TenantID != tenantID {
		return nil, nil
	}
	cp := *r
	return &cp, nil
}

func (f *fakeRuleRepo) Update(ctx context.Context, rule *domain.AssuranceRule) error {
	f.updateCalls++
	if f.updateErr != nil {
		return f.updateErr
	}
	if _, ok := f.rules[rule.ID]; !ok {
		return domain.ErrRuleNotFound
	}
	cp := *rule
	f.rules[rule.ID] = &cp
	return nil
}

func (f *fakeRuleRepo) ListActive(ctx context.Context, tenantID string) ([]domain.AssuranceRule, error) {
	var out []domain.AssuranceRule
	for _, r := range f.rules {
		if r.TenantID == tenantID && r.Status == domain.RuleStatusActive {
			out = append(out, *r)
		}
	}
	return out, nil
}

func (f *fakeRuleRepo) ListByTenant(ctx context.Context, tenantID string, limit int, cursor string) ([]domain.AssuranceRule, string, error) {
	var out []domain.AssuranceRule
	for _, r := range f.rules {
		if r.TenantID == tenantID {
			out = append(out, *r)
		}
	}
	return out, "", nil
}

func (f *fakeRuleRepo) ListByRunType(ctx context.Context, tenantID, runType string) ([]domain.AssuranceRule, error) {
	var out []domain.AssuranceRule
	for _, r := range f.rules {
		if r.TenantID == tenantID && r.ApplicableRunType == runType {
			out = append(out, *r)
		}
	}
	return out, nil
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
type fakeTxManager struct{}

func (f *fakeTxManager) WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	return fn(ctx)
}
