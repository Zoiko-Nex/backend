package settlement

import (
	"context"
	"sync"

	"zoikonex/payments/internal/domain/outbox"
	paymentDomain "zoikonex/payments/internal/domain/payment"
	domain "zoikonex/payments/internal/domain/settlement"

	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"
)

// ─── fake settlement.Repository ──────────────────────────────────────────────

type fakeSettlementRepo struct {
	mu   sync.Mutex
	byID map[string]*domain.Settlement

	createErr   error
	createCalls int
}

func newFakeSettlementRepo() *fakeSettlementRepo {
	return &fakeSettlementRepo{byID: map[string]*domain.Settlement{}}
}

func (f *fakeSettlementRepo) Create(_ context.Context, s *domain.Settlement) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createCalls++
	if f.createErr != nil {
		return f.createErr
	}
	cp := *s
	f.byID[s.ID] = &cp
	return nil
}

func (f *fakeSettlementRepo) GetByID(_ context.Context, tenantID, id string) (*domain.Settlement, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.byID[id]
	if !ok || s.TenantID != tenantID {
		return nil, nil
	}
	cp := *s
	return &cp, nil
}

func (f *fakeSettlementRepo) ListByIntent(_ context.Context, tenantID, paymentIntentID string) ([]domain.Settlement, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []domain.Settlement
	for _, s := range f.byID {
		if s.TenantID == tenantID && s.PaymentIntentID == paymentIntentID {
			out = append(out, *s)
		}
	}
	return out, nil
}

// ─── fake payment.Repository ──────────────────────────────────────────────────

type fakePaymentRepo struct {
	mu   sync.Mutex
	byID map[string]*paymentDomain.PaymentIntent

	events []paymentDomain.PaymentEvent

	updateErr   error
	updateCalls int
}

func newFakePaymentRepo() *fakePaymentRepo {
	return &fakePaymentRepo{byID: map[string]*paymentDomain.PaymentIntent{}}
}

func (f *fakePaymentRepo) put(pi *paymentDomain.PaymentIntent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := *pi
	f.byID[pi.ID] = &cp
}

func (f *fakePaymentRepo) Create(_ context.Context, pi *paymentDomain.PaymentIntent) error {
	f.put(pi)
	return nil
}

func (f *fakePaymentRepo) Update(_ context.Context, pi *paymentDomain.PaymentIntent) error {
	f.mu.Lock()
	f.updateCalls++
	f.mu.Unlock()
	if f.updateErr != nil {
		return f.updateErr
	}
	f.put(pi)
	return nil
}

func (f *fakePaymentRepo) GetByID(_ context.Context, tenantID, id string) (*paymentDomain.PaymentIntent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	pi, ok := f.byID[id]
	if !ok || pi.TenantID != tenantID {
		return nil, nil
	}
	cp := *pi
	return &cp, nil
}

func (f *fakePaymentRepo) FindByIdempotencyKey(_ context.Context, tenantID, idempotencyKey string) (*paymentDomain.PaymentIntent, error) {
	return nil, nil
}

// GetByIDForUpdate has no lock to take in memory; it reads like GetByID.
func (f *fakePaymentRepo) GetByIDForUpdate(ctx context.Context, tenantID, id string) (*paymentDomain.PaymentIntent, error) {
	return f.GetByID(ctx, tenantID, id)
}

func (f *fakePaymentRepo) FindByProviderPaymentID(_ context.Context, tenantID, providerName, providerPaymentID string) (*paymentDomain.PaymentIntent, error) {
	return nil, nil
}

func (f *fakePaymentRepo) ListByAccount(_ context.Context, tenantID, accountID, status string, limit int, cursor string) ([]paymentDomain.PaymentIntent, string, error) {
	return nil, "", nil
}

func (f *fakePaymentRepo) ListByTenant(_ context.Context, tenantID, status string, limit int, cursor string) ([]paymentDomain.PaymentIntent, string, error) {
	return nil, "", nil
}

func (f *fakePaymentRepo) AppendEvent(_ context.Context, ev *paymentDomain.PaymentEvent) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, *ev)
	return nil
}

func (f *fakePaymentRepo) ListEvents(_ context.Context, tenantID, paymentIntentID string) ([]paymentDomain.PaymentEvent, error) {
	return nil, nil
}

func (f *fakePaymentRepo) ProviderEventSeen(_ context.Context, tenantID, providerEventID string) (bool, error) {
	return false, nil
}

func (f *fakePaymentRepo) CountByStatus(_ context.Context, tenantID string) (map[string]int, error) {
	return nil, nil
}

// ─── fake outbox.Repository ──────────────────────────────────────────────────

type fakeOutbox struct {
	mu        sync.Mutex
	messages  []outbox.Outbox
	createErr error
}

func (f *fakeOutbox) Create(_ context.Context, msg *outbox.Outbox) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.createErr != nil {
		return f.createErr
	}
	f.messages = append(f.messages, *msg)
	return nil
}

func (f *fakeOutbox) GetPending(_ context.Context, limit int) ([]outbox.Outbox, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]outbox.Outbox{}, f.messages...), nil
}

func (f *fakeOutbox) MarkProcessed(_ context.Context, id string) error { return nil }

func (f *fakeOutbox) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.messages)
}

// ─── fake TxManager ───────────────────────────────────────────────────────────

type fakeTxManager struct{}

func (f *fakeTxManager) WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	return fn(ctx)
}

// ─── fake evidenceclient.Client ──────────────────────────────────────────────

type fakeEvidence struct {
	appendErr   error
	evidenceID  string
	appendCalls int
}

func (f *fakeEvidence) Append(_ context.Context, req *evidenceclient.AppendRequest) (*evidenceclient.AppendResponse, error) {
	f.appendCalls++
	if f.appendErr != nil {
		return nil, f.appendErr
	}
	id := f.evidenceID
	if id == "" {
		id = "ev_fake_1"
	}
	return &evidenceclient.AppendResponse{EvidenceID: id}, nil
}

func (f *fakeEvidence) Verify(_ context.Context, evidenceID string) (*evidenceclient.VerifyResponse, error) {
	return &evidenceclient.VerifyResponse{EvidenceID: evidenceID, Valid: true}, nil
}

func (f *fakePaymentRepo) CountSimulated(_ context.Context, _ string) (int, error) { return 0, nil }
