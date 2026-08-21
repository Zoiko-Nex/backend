package fraudrule

import (
	"context"
	"errors"

	domainfraudcase "zoikonex/fraud-risk/internal/domain/fraudcase"
	domainfraudrule "zoikonex/fraud-risk/internal/domain/fraudrule"
)

// fakeFraudRuleRepo is an in-memory stand-in for fraudrule.FraudRuleRepository.
type fakeFraudRuleRepo struct {
	rules       map[string]*domainfraudrule.FraudRule
	createErr   error
	getErr      error
	updateErr   error
	listErr     error
	updateCalls int
}

func newFakeFraudRuleRepo() *fakeFraudRuleRepo {
	return &fakeFraudRuleRepo{rules: map[string]*domainfraudrule.FraudRule{}}
}

func (f *fakeFraudRuleRepo) Create(ctx context.Context, rule *domainfraudrule.FraudRule) error {
	if f.createErr != nil {
		return f.createErr
	}
	cp := *rule
	f.rules[rule.ID] = &cp
	return nil
}

func (f *fakeFraudRuleRepo) GetByID(ctx context.Context, tenantID, id string) (*domainfraudrule.FraudRule, error) {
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

func (f *fakeFraudRuleRepo) Update(ctx context.Context, rule *domainfraudrule.FraudRule) error {
	f.updateCalls++
	if f.updateErr != nil {
		return f.updateErr
	}
	if _, ok := f.rules[rule.ID]; !ok {
		return errors.New("not found")
	}
	cp := *rule
	f.rules[rule.ID] = &cp
	return nil
}

func (f *fakeFraudRuleRepo) ListActive(ctx context.Context, tenantID string) ([]domainfraudrule.FraudRule, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	var out []domainfraudrule.FraudRule
	for _, r := range f.rules {
		if r.TenantID == tenantID && r.Status == domainfraudrule.RuleStatusActive {
			out = append(out, *r)
		}
	}
	return out, nil
}

func (f *fakeFraudRuleRepo) ListByTenant(ctx context.Context, tenantID string, limit int, cursor string) ([]domainfraudrule.FraudRule, string, error) {
	if f.listErr != nil {
		return nil, "", f.listErr
	}
	var out []domainfraudrule.FraudRule
	for _, r := range f.rules {
		if r.TenantID == tenantID {
			out = append(out, *r)
		}
	}
	return out, "", nil
}

// fakeOutboxRepo is an in-memory stand-in for fraudcase.OutboxRepository.
type fakeOutboxRepo struct {
	messages  []*domainfraudcase.Outbox
	createErr error
}

func (f *fakeOutboxRepo) Create(ctx context.Context, msg *domainfraudcase.Outbox) error {
	if f.createErr != nil {
		return f.createErr
	}
	f.messages = append(f.messages, msg)
	return nil
}

func (f *fakeOutboxRepo) GetPending(ctx context.Context, limit int) ([]domainfraudcase.Outbox, error) {
	return nil, nil
}

func (f *fakeOutboxRepo) MarkProcessed(ctx context.Context, id string) error {
	return nil
}

func (f *fakeOutboxRepo) MarkFailed(ctx context.Context, id, lastError string, maxRetries int) error {
	return nil
}

// fakeTxManager runs the given function inline, with no real transaction semantics.
type fakeTxManager struct{}

func (f *fakeTxManager) WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	return fn(ctx)
}
