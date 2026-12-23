package payment

import (
	"context"
	"errors"
	"sync"

	"zoikonex/payments/internal/domain/outbox"
	domain "zoikonex/payments/internal/domain/payment"
	"zoikonex/payments/internal/domain/provider"

	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"
)

// ─── fake payment.Repository ─────────────────────────────────────────────────

type fakeRepo struct {
	mu sync.Mutex

	byID       map[string]*domain.PaymentIntent
	byIdemKey  map[string]string // idempotency_key -> id
	byProvider map[string]string // provider_name|provider_payment_id -> id
	events     []domain.PaymentEvent
	seenEvents map[string]bool

	createErr error
	updateErr error
	getErr    error

	createCalls int
	updateCalls int
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{
		byID:       map[string]*domain.PaymentIntent{},
		byIdemKey:  map[string]string{},
		byProvider: map[string]string{},
		seenEvents: map[string]bool{},
	}
}

func (f *fakeRepo) Create(_ context.Context, pi *domain.PaymentIntent) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createCalls++
	if f.createErr != nil {
		return f.createErr
	}
	if pi.ID == "" {
		return errors.New("fakeRepo: missing id")
	}
	cp := *pi
	f.byID[pi.ID] = &cp
	f.byIdemKey[pi.IdempotencyKey] = pi.ID
	if pi.ProviderPaymentID != "" {
		f.byProvider[pi.ProviderName+"|"+pi.ProviderPaymentID] = pi.ID
	}
	return nil
}

func (f *fakeRepo) Update(_ context.Context, pi *domain.PaymentIntent) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updateCalls++
	if f.updateErr != nil {
		return f.updateErr
	}
	existing, ok := f.byID[pi.ID]
	if !ok {
		return domain.ErrNotFound
	}
	// Emulate optimistic locking: caller must hold the latest version - 1 to move forward.
	if existing.Version >= pi.Version {
		return errors.New("concurrency conflict: entity version mismatch")
	}
	cp := *pi
	f.byID[pi.ID] = &cp
	if pi.ProviderPaymentID != "" {
		f.byProvider[pi.ProviderName+"|"+pi.ProviderPaymentID] = pi.ID
	}
	return nil
}

func (f *fakeRepo) GetByID(_ context.Context, tenantID, id string) (*domain.PaymentIntent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.getErr != nil {
		return nil, f.getErr
	}
	pi, ok := f.byID[id]
	if !ok || pi.TenantID != tenantID {
		return nil, nil
	}
	cp := *pi
	return &cp, nil
}

func (f *fakeRepo) FindByIdempotencyKey(_ context.Context, tenantID, idempotencyKey string) (*domain.PaymentIntent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id, ok := f.byIdemKey[idempotencyKey]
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

// GetByIDForUpdate has no lock to take in memory; it reads like GetByID.
func (f *fakeRepo) GetByIDForUpdate(ctx context.Context, tenantID, id string) (*domain.PaymentIntent, error) {
	return f.GetByID(ctx, tenantID, id)
}

func (f *fakeRepo) FindByProviderPaymentID(_ context.Context, tenantID, providerName, providerPaymentID string) (*domain.PaymentIntent, error) {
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

func (f *fakeRepo) ListByAccount(_ context.Context, tenantID, accountID, status string, limit int, cursor string) ([]domain.PaymentIntent, string, error) {
	return nil, "", nil
}

func (f *fakeRepo) ListByTenant(_ context.Context, tenantID, status string, limit int, cursor string) ([]domain.PaymentIntent, string, error) {
	return nil, "", nil
}

func (f *fakeRepo) AppendEvent(_ context.Context, ev *domain.PaymentEvent) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, *ev)
	if ev.ProviderEventID != "" {
		f.seenEvents[ev.ProviderEventID] = true
	}
	return nil
}

func (f *fakeRepo) ListEvents(_ context.Context, tenantID, paymentIntentID string) ([]domain.PaymentEvent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []domain.PaymentEvent
	for _, ev := range f.events {
		if ev.PaymentIntentID == paymentIntentID && ev.TenantID == tenantID {
			out = append(out, ev)
		}
	}
	return out, nil
}

func (f *fakeRepo) ProviderEventSeen(_ context.Context, tenantID, providerEventID string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.seenEvents[providerEventID], nil
}

func (f *fakeRepo) CountByStatus(_ context.Context, tenantID string) (map[string]int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	counts := map[string]int{}
	for _, pi := range f.byID {
		if pi.TenantID == tenantID {
			counts[pi.Status]++
		}
	}
	return counts, nil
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

func (f *fakeOutbox) MarkProcessed(_ context.Context, id string) error {
	return nil
}

func (f *fakeOutbox) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.messages)
}

// ─── fake provider.Gateway ───────────────────────────────────────────────────

type fakeGateway struct {
	authorizeResult provider.AuthorizeResult
	authorizeErr    error
	captureResult   provider.CaptureResult
	captureErr      error
	refundResult    provider.RefundResult
	refundErr       error

	authorizeCalls int
	captureCalls   int
	refundCalls    int
}

func (f *fakeGateway) Authorize(_ context.Context, req provider.AuthorizeRequest) (provider.AuthorizeResult, error) {
	f.authorizeCalls++
	return f.authorizeResult, f.authorizeErr
}

func (f *fakeGateway) Capture(_ context.Context, req provider.CaptureRequest) (provider.CaptureResult, error) {
	f.captureCalls++
	return f.captureResult, f.captureErr
}

func (f *fakeGateway) Refund(_ context.Context, req provider.RefundRequest) (provider.RefundResult, error) {
	f.refundCalls++
	return f.refundResult, f.refundErr
}

// ─── fake TxManager ───────────────────────────────────────────────────────────
//
// Emulates real transactional rollback semantics against fakeRepo/fakeOutbox:
// it snapshots both stores before running fn, and restores the snapshot if fn
// returns an error — mirroring the real pgxTxManager's rollback behavior so
// tests can assert that a failed step (e.g. an outbox write) leaves no partial
// state change behind.

type fakeTxManager struct {
	failBeforeFn bool
	repo         *fakeRepo
	outbox       *fakeOutbox
}

func (f *fakeTxManager) WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	if f.failBeforeFn {
		return errors.New("fakeTxManager: begin failed")
	}

	var repoSnapshot map[string]domain.PaymentIntent
	var eventsSnapshot []domain.PaymentEvent
	var outboxSnapshot []outbox.Outbox
	if f.repo != nil {
		f.repo.mu.Lock()
		repoSnapshot = make(map[string]domain.PaymentIntent, len(f.repo.byID))
		for k, v := range f.repo.byID {
			repoSnapshot[k] = *v
		}
		eventsSnapshot = append([]domain.PaymentEvent{}, f.repo.events...)
		f.repo.mu.Unlock()
	}
	if f.outbox != nil {
		f.outbox.mu.Lock()
		outboxSnapshot = append([]outbox.Outbox{}, f.outbox.messages...)
		f.outbox.mu.Unlock()
	}

	err := fn(ctx)
	if err != nil {
		if f.repo != nil {
			f.repo.mu.Lock()
			f.repo.byID = map[string]*domain.PaymentIntent{}
			for k := range repoSnapshot {
				v := repoSnapshot[k]
				f.repo.byID[k] = &v
			}
			f.repo.events = eventsSnapshot
			f.repo.mu.Unlock()
		}
		if f.outbox != nil {
			f.outbox.mu.Lock()
			f.outbox.messages = outboxSnapshot
			f.outbox.mu.Unlock()
		}
	}
	return err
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
	return &evidenceclient.VerifyResponse{EvidenceID: evidenceID, Valid: true, HashValid: true, ChainValid: true, SignatureValid: true}, nil
}

func (f *fakeRepo) CountSimulated(_ context.Context, _ string) (int, error) { return 0, nil }
