package fraudcase

import (
	"context"
	"errors"

	domainfraudcase "zoikonex/fraud-risk/internal/domain/fraudcase"
)

// fakeFraudCaseRepo is an in-memory stand-in for fraudcase.FraudCaseRepository.
type fakeFraudCaseRepo struct {
	cases       map[string]*domainfraudcase.FraudCase
	createErr   error
	getErr      error
	updateErr   error
	listErr     error
	updateCalls int
}

func newFakeFraudCaseRepo() *fakeFraudCaseRepo {
	return &fakeFraudCaseRepo{cases: map[string]*domainfraudcase.FraudCase{}}
}

func (f *fakeFraudCaseRepo) Create(ctx context.Context, fc *domainfraudcase.FraudCase) error {
	if f.createErr != nil {
		return f.createErr
	}
	cp := *fc
	f.cases[fc.ID] = &cp
	return nil
}

func (f *fakeFraudCaseRepo) GetByID(ctx context.Context, tenantID, id string) (*domainfraudcase.FraudCase, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	fc, ok := f.cases[id]
	if !ok || fc.TenantID != tenantID {
		return nil, nil
	}
	cp := *fc
	return &cp, nil
}

func (f *fakeFraudCaseRepo) Update(ctx context.Context, fc *domainfraudcase.FraudCase) error {
	f.updateCalls++
	if f.updateErr != nil {
		return f.updateErr
	}
	if _, ok := f.cases[fc.ID]; !ok {
		return errors.New("not found")
	}
	cp := *fc
	f.cases[fc.ID] = &cp
	return nil
}

func (f *fakeFraudCaseRepo) ListByTenant(ctx context.Context, tenantID, status, caseType, riskLevel string, limit int, cursor string) ([]domainfraudcase.FraudCase, string, error) {
	if f.listErr != nil {
		return nil, "", f.listErr
	}
	var out []domainfraudcase.FraudCase
	for _, fc := range f.cases {
		if fc.TenantID == tenantID {
			out = append(out, *fc)
		}
	}
	return out, "", nil
}

func (f *fakeFraudCaseRepo) ListByCustomer(ctx context.Context, tenantID, customerID string, limit int) ([]domainfraudcase.FraudCase, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	var out []domainfraudcase.FraudCase
	for _, fc := range f.cases {
		if fc.TenantID == tenantID && fc.CustomerID == customerID {
			out = append(out, *fc)
		}
	}
	return out, nil
}

func (f *fakeFraudCaseRepo) CountByStatus(ctx context.Context, tenantID string) (map[string]int, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	counts := map[string]int{}
	for _, fc := range f.cases {
		if fc.TenantID == tenantID {
			counts[fc.Status]++
		}
	}
	return counts, nil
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
