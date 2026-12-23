package refund

import (
	"context"
	"errors"
	"sync"

	"zoikonex/payments/internal/domain/outbox"
	paymentDomain "zoikonex/payments/internal/domain/payment"
	"zoikonex/payments/internal/domain/provider"
	domain "zoikonex/payments/internal/domain/refund"

	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"
)

// ─── fake refund.Repository ───────────────────────────────────────────────────

type fakeRefundRepo struct {
	mu sync.Mutex

	byID      map[string]*domain.Refund
	byIdemKey map[string]string

	createErr error
	sumErr    error

	createCalls int

	// dispatching holds the refunds whose dispatch lock is taken; lockBusy
	// counts refused attempts and lockErr fails every attempt.
	dispatching map[string]bool
	lockBusy    int
	lockErr     error
}

func newFakeRefundRepo() *fakeRefundRepo {
	return &fakeRefundRepo{
		byID:      map[string]*domain.Refund{},
		byIdemKey: map[string]string{},
	}
}

func (f *fakeRefundRepo) Create(_ context.Context, r *domain.Refund) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createCalls++
	if f.createErr != nil {
		return f.createErr
	}
	cp := *r
	f.byID[r.ID] = &cp
	f.byIdemKey[r.IdempotencyKey] = r.ID
	return nil
}

func (f *fakeRefundRepo) Update(_ context.Context, r *domain.Refund) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := *r
	f.byID[r.ID] = &cp
	return nil
}

func (f *fakeRefundRepo) GetByID(_ context.Context, tenantID, id string) (*domain.Refund, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.byID[id]
	if !ok || r.TenantID != tenantID {
		return nil, nil
	}
	cp := *r
	return &cp, nil
}

func (f *fakeRefundRepo) FindByIdempotencyKey(_ context.Context, tenantID, idempotencyKey string) (*domain.Refund, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id, ok := f.byIdemKey[idempotencyKey]
	if !ok {
		return nil, nil
	}
	r := f.byID[id]
	if r == nil || r.TenantID != tenantID {
		return nil, nil
	}
	cp := *r
	return &cp, nil
}

func (f *fakeRefundRepo) ListByIntent(_ context.Context, tenantID, paymentIntentID string) ([]domain.Refund, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []domain.Refund
	for _, r := range f.byID {
		if r.TenantID == tenantID && r.PaymentIntentID == paymentIntentID {
			out = append(out, *r)
		}
	}
	return out, nil
}

func (f *fakeRefundRepo) SumRefundedMinor(_ context.Context, tenantID, paymentIntentID string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sumErr != nil {
		return 0, f.sumErr
	}
	var sum int64
	for _, r := range f.byID {
		if r.TenantID == tenantID && r.PaymentIntentID == paymentIntentID && r.Status != domain.StatusFailed {
			sum += r.RefundAmountMinor
		}
	}
	return sum, nil
}

// GetByIDForUpdate has no lock to take in memory; it reads like GetByID.
func (f *fakeRefundRepo) GetByIDForUpdate(ctx context.Context, tenantID, id string) (*domain.Refund, error) {
	return f.GetByID(ctx, tenantID, id)
}

func (f *fakeRefundRepo) SumSettledMinor(_ context.Context, tenantID, paymentIntentID string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var sum int64
	for _, r := range f.byID {
		if r.TenantID == tenantID && r.PaymentIntentID == paymentIntentID &&
			(r.Status == domain.StatusProcessing || r.Status == domain.StatusCompleted) {
			sum += r.RefundAmountMinor
		}
	}
	return sum, nil
}

// TryLockDispatch stands in for the advisory lock: one holder per refund.
func (f *fakeRefundRepo) TryLockDispatch(_ context.Context, tenantID, refundID string) (func(), bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.lockErr != nil {
		return nil, false, f.lockErr
	}
	key := tenantID + "/" + refundID
	if f.dispatching == nil {
		f.dispatching = map[string]bool{}
	}
	if f.dispatching[key] {
		f.lockBusy++
		return nil, false, nil
	}
	f.dispatching[key] = true
	var once sync.Once
	return func() {
		once.Do(func() {
			f.mu.Lock()
			defer f.mu.Unlock()
			delete(f.dispatching, key)
		})
	}, true, nil
}

// ─── fake payment.Repository (only the methods refund usecase needs) ────────

type fakePaymentRepo struct {
	mu sync.Mutex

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

// ─── fake provider.Gateway ───────────────────────────────────────────────────

type fakeGateway struct {
	mu           sync.Mutex
	refundResult provider.RefundResult
	refundErr    error
	refundCalls  int
	refundReqs   []provider.RefundRequest
	// unconfigured makes the gateway report that no provider is connected,
	// as provider.UnconfiguredGateway does.
	unconfigured bool
	// release, when set, holds every Refund call until it is closed; each
	// call first signals on entered (buffered) if there is room.
	entered chan struct{}
	release chan struct{}
}

func (f *fakeGateway) Configured() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.unconfigured
}

// set changes what the next refund call answers.
func (f *fakeGateway) set(res provider.RefundResult, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refundResult, f.refundErr = res, err
}

func (f *fakeGateway) setConfigured(configured bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unconfigured = !configured
}

func (f *fakeGateway) requests() []provider.RefundRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]provider.RefundRequest(nil), f.refundReqs...)
}

func (f *fakeGateway) Authorize(_ context.Context, req provider.AuthorizeRequest) (provider.AuthorizeResult, error) {
	return provider.AuthorizeResult{}, errors.New("not implemented")
}

func (f *fakeGateway) Capture(_ context.Context, req provider.CaptureRequest) (provider.CaptureResult, error) {
	return provider.CaptureResult{}, errors.New("not implemented")
}

func (f *fakeGateway) Refund(_ context.Context, req provider.RefundRequest) (provider.RefundResult, error) {
	f.mu.Lock()
	f.refundCalls++
	f.refundReqs = append(f.refundReqs, req)
	res, err, entered, release := f.refundResult, f.refundErr, f.entered, f.release
	f.mu.Unlock()
	if release != nil {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
	}
	return res, err
}

// ─── fake TxManager (no-op passthrough; refund usecase tests assert via
// repo/outbox call counts rather than rollback semantics) ────────────────────

type fakeTxManager struct{}

func (f *fakeTxManager) WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	return fn(ctx)
}

// serialTxManager runs one transaction at a time, standing in for the row lock
// GetByIDForUpdate takes on the payment intent: every refund transaction for an
// intent locks it first, so transactions on one intent never interleave.
type serialTxManager struct{ mu sync.Mutex }

func (f *serialTxManager) WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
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
