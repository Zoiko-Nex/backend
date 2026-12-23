package webhook

import (
	"context"
	"sync"

	"zoikonex/payments/internal/domain/outbox"
	paymentDomain "zoikonex/payments/internal/domain/payment"

	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"
)

// ─── fake payment.Repository ──────────────────────────────────────────────────

type fakePaymentRepo struct {
	mu sync.Mutex

	byID       map[string]*paymentDomain.PaymentIntent
	byProvider map[string]string // provider_name|provider_payment_id -> id

	events     []paymentDomain.PaymentEvent
	seenEvents map[string]bool

	updateErr   error
	updateCalls int
}

func newFakePaymentRepo() *fakePaymentRepo {
	return &fakePaymentRepo{
		byID:       map[string]*paymentDomain.PaymentIntent{},
		byProvider: map[string]string{},
		seenEvents: map[string]bool{},
	}
}

func (f *fakePaymentRepo) put(pi *paymentDomain.PaymentIntent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := *pi
	f.byID[pi.ID] = &cp
	if pi.ProviderPaymentID != "" {
		f.byProvider[pi.ProviderName+"|"+pi.ProviderPaymentID] = pi.ID
	}
}

func (f *fakePaymentRepo) markEventSeen(providerEventID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seenEvents[providerEventID] = true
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
	f.mu.Lock()
	defer f.mu.Unlock()
	id, ok := f.byProvider[providerName+"|"+providerPaymentID]
	if !ok {
		return nil, nil
	}
	pi := f.byID[id]
	if pi == nil || pi.TenantID != tenantID {
		return nil, nil
	}
	cp := *pi
	return &cp, nil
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
	if ev.ProviderEventID != "" {
		f.seenEvents[ev.ProviderEventID] = true
	}
	return nil
}

func (f *fakePaymentRepo) ListEvents(_ context.Context, tenantID, paymentIntentID string) ([]paymentDomain.PaymentEvent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []paymentDomain.PaymentEvent
	for _, ev := range f.events {
		if ev.PaymentIntentID == paymentIntentID {
			out = append(out, ev)
		}
	}
	return out, nil
}

func (f *fakePaymentRepo) ProviderEventSeen(_ context.Context, tenantID, providerEventID string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.seenEvents[providerEventID], nil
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

func (f *fakeOutbox) eventTypes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, m := range f.messages {
		out = append(out, m.EventType)
	}
	return out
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
