package risksignal

import (
	"context"
	"time"
	"zoikonex/fraud-risk/internal/repository/postgres"

	domainfraudcase "zoikonex/fraud-risk/internal/domain/fraudcase"
	domainrisksignal "zoikonex/fraud-risk/internal/domain/risksignal"
)

// fakeSignalRepo is an in-memory stand-in for risksignal.RiskSignalRepository.
type fakeSignalRepo struct {
	signals     []domainrisksignal.RiskSignal
	createErr   error
	listErr     error
	countErr    error
	createCalls int
}

func (f *fakeSignalRepo) Create(ctx context.Context, signal *domainrisksignal.RiskSignal) error {
	f.createCalls++
	if f.createErr != nil {
		return f.createErr
	}
	f.signals = append(f.signals, *signal)
	return nil
}

func (f *fakeSignalRepo) ListByCaseID(ctx context.Context, caseID string, limit int) ([]domainrisksignal.RiskSignal, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	var out []domainrisksignal.RiskSignal
	for _, s := range f.signals {
		if s.FraudCaseID == caseID {
			out = append(out, s)
		}
	}
	return out, nil
}

func (f *fakeSignalRepo) ListByTenant(ctx context.Context, tenantID string, limit int, cursor string) ([]domainrisksignal.RiskSignal, string, error) {
	if f.listErr != nil {
		return nil, "", f.listErr
	}
	var out []domainrisksignal.RiskSignal
	for _, s := range f.signals {
		if s.TenantID == tenantID {
			out = append(out, s)
		}
	}
	return out, "", nil
}

func (f *fakeSignalRepo) CountByCaseID(ctx context.Context, caseID string) (int, error) {
	if f.countErr != nil {
		return 0, f.countErr
	}
	count := 0
	for _, s := range f.signals {
		if s.FraudCaseID == caseID {
			count++
		}
	}
	return count, nil
}

// fakeCaseRepo is an in-memory stand-in for fraudcase.FraudCaseRepository.
type fakeCaseRepo struct {
	cases       map[string]*domainfraudcase.FraudCase
	getErr      error
	updateErr   error
	updateCalls int
	// conflicts: the next N Update calls fail with a version conflict, as when
	// another signal moved the case at the same time.
	conflicts int
}

func newFakeCaseRepo() *fakeCaseRepo {
	return &fakeCaseRepo{cases: map[string]*domainfraudcase.FraudCase{}}
}

func (f *fakeCaseRepo) Create(ctx context.Context, fc *domainfraudcase.FraudCase) error {
	cp := *fc
	f.cases[fc.ID] = &cp
	return nil
}

func (f *fakeCaseRepo) GetByID(ctx context.Context, tenantID, id string) (*domainfraudcase.FraudCase, error) {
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

func (f *fakeCaseRepo) Update(ctx context.Context, fc *domainfraudcase.FraudCase) error {
	f.updateCalls++
	if f.conflicts > 0 {
		f.conflicts--
		return postgres.ErrConcurrencyConflict
	}
	if f.updateErr != nil {
		return f.updateErr
	}
	cp := *fc
	f.cases[fc.ID] = &cp
	return nil
}

func (f *fakeCaseRepo) ListByTenant(ctx context.Context, tenantID, status, caseType, riskLevel string, limit int, cursor string) ([]domainfraudcase.FraudCase, string, error) {
	return nil, "", nil
}

func (f *fakeCaseRepo) ListByCustomer(ctx context.Context, tenantID, customerID string, limit int) ([]domainfraudcase.FraudCase, error) {
	return nil, nil
}

func (f *fakeCaseRepo) CountByStatus(ctx context.Context, tenantID string) (map[string]int, error) {
	return nil, nil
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

// fakeTxManager runs the given function inline. When signals or outbox is
// set, a failed function rolls back what it appended to them, as a real
// transaction would.
type fakeTxManager struct {
	signals *fakeSignalRepo
	outbox  *fakeOutboxRepo
}

func (f *fakeTxManager) WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	ns, no := 0, 0
	if f.signals != nil {
		ns = len(f.signals.signals)
	}
	if f.outbox != nil {
		no = len(f.outbox.messages)
	}
	err := fn(ctx)
	if err != nil {
		if f.signals != nil {
			f.signals.signals = f.signals.signals[:ns]
		}
		if f.outbox != nil {
			f.outbox.messages = f.outbox.messages[:no]
		}
	}
	return err
}

// fakeScorer is a configurable stand-in for risksignal.AIScorer.
type fakeScorer struct {
	resp  *domainrisksignal.AIScoreResponse
	err   error
	calls int
}

func (f *fakeScorer) Score(ctx context.Context, req domainrisksignal.AIScoreRequest) (*domainrisksignal.AIScoreResponse, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	return f.resp, nil
}

func (f *fakeCaseRepo) FindOpenCaseForSubject(ctx context.Context, tenantID string, subject domainfraudcase.CaseSubject) (string, error) {
	var best *domainfraudcase.FraudCase
	rank := func(fc *domainfraudcase.FraudCase) int {
		switch {
		case subject.SubscriberID != "" && fc.SubscriberID == subject.SubscriberID:
			return 0
		case subject.AccountID != "" && fc.AccountID == subject.AccountID:
			return 1
		case subject.CustomerID != "" && fc.CustomerID == subject.CustomerID:
			return 2
		}
		return -1
	}
	for _, fc := range f.cases {
		if fc.TenantID != tenantID || fc.DeletedAt != nil {
			continue
		}
		switch fc.Status {
		case domainfraudcase.StatusOpen, domainfraudcase.StatusInvestigating, domainfraudcase.StatusEscalated:
		default:
			continue
		}
		r := rank(fc)
		if r < 0 {
			continue
		}
		if best == nil || r < rank(best) || (r == rank(best) && fc.DetectedAt.After(best.DetectedAt)) {
			best = fc
		}
	}
	if best == nil {
		return "", nil
	}
	return best.ID, nil
}

func (f *fakeCaseRepo) SIMSwapMetrics(context.Context, string, time.Time, time.Time) (*domainfraudcase.SIMSwapMetrics, error) {
	return &domainfraudcase.SIMSwapMetrics{}, nil
}
