package webhook

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dlqdom "zoikonex/integration-ecosystem/internal/domain/dlq"
	domwh "zoikonex/integration-ecosystem/internal/domain/webhook"
	dlqUC "zoikonex/integration-ecosystem/internal/usecase/dlq"
)

// ─── Fakes ────────────────────────────────────────────────────────────────────

type fakeSubRepo struct {
	mu       sync.Mutex
	sub      *domwh.Subscription
	outcomes []bool
	reasons  []string
	paused   bool
	pauseAt  int
	failures int
}

func (f *fakeSubRepo) Create(context.Context, *domwh.Subscription) error { return nil }
func (f *fakeSubRepo) GetByID(context.Context, string) (*domwh.Subscription, error) {
	return f.sub, nil
}
func (f *fakeSubRepo) GetForDispatch(context.Context, string) (*domwh.Subscription, error) {
	return f.sub, nil
}
func (f *fakeSubRepo) ListByTenant(context.Context, string) ([]domwh.Subscription, error) {
	return nil, nil
}
func (f *fakeSubRepo) ListActiveForEvent(context.Context, string, string) ([]domwh.Subscription, error) {
	if f.sub == nil {
		return nil, nil
	}
	return []domwh.Subscription{*f.sub}, nil
}
func (f *fakeSubRepo) Update(context.Context, *domwh.Subscription) error { return nil }
func (f *fakeSubRepo) Delete(context.Context, string) error             { return nil }
func (f *fakeSubRepo) RecordOutcome(_ context.Context, _ string, success bool, reason string, pauseThreshold int) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.outcomes = append(f.outcomes, success)
	f.reasons = append(f.reasons, reason)
	if success {
		f.failures = 0
		return false, nil
	}
	f.failures++
	if pauseThreshold > 0 && f.failures >= pauseThreshold {
		f.paused = true
		f.pauseAt = f.failures
		return true, nil
	}
	return false, nil
}

type fakeDeliveryRepo struct {
	mu      sync.Mutex
	queue   []domwh.Delivery
	updates []domwh.Delivery
	requeue []string
}

func (f *fakeDeliveryRepo) Create(_ context.Context, d *domwh.Delivery) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, existing := range f.queue {
		if existing.SubscriptionID == d.SubscriptionID && existing.EventID == d.EventID {
			return false, nil
		}
	}
	d.DeliveryID = "del_" + d.EventID
	f.queue = append(f.queue, *d)
	return true, nil
}
func (f *fakeDeliveryRepo) GetByID(context.Context, string) (*domwh.Delivery, error) {
	return nil, nil
}
func (f *fakeDeliveryRepo) ListByTenant(context.Context, string, string, int) ([]domwh.Delivery, error) {
	return f.queue, nil
}
func (f *fakeDeliveryRepo) Update(_ context.Context, d *domwh.Delivery) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updates = append(f.updates, *d)
	return nil
}
func (f *fakeDeliveryRepo) ClaimDue(_ context.Context, limit int, _ time.Time) ([]domwh.Delivery, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.queue) == 0 {
		return nil, nil
	}
	if limit > len(f.queue) {
		limit = len(f.queue)
	}
	claimed := f.queue[:limit]
	f.queue = f.queue[limit:]
	return claimed, nil
}
func (f *fakeDeliveryRepo) Requeue(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requeue = append(f.requeue, id)
	return nil
}
func (f *fakeDeliveryRepo) ReleaseStale(context.Context, time.Duration) (int, error) {
	return 0, nil
}

type fakeDLQ struct {
	mu       sync.Mutex
	enqueued []dlqUC.EnqueueRequest
}

func (f *fakeDLQ) EnqueueRecord(_ context.Context, req dlqUC.EnqueueRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.enqueued = append(f.enqueued, req)
	return nil
}
func (f *fakeDLQ) ReprocessRecord(context.Context, string) error { return nil }
func (f *fakeDLQ) WriteOffRecord(context.Context, string) error  { return nil }
func (f *fakeDLQ) GetRecord(context.Context, string) (*dlqdom.DLQRecord, error) {
	return nil, nil
}
func (f *fakeDLQ) ListPending(context.Context, string, int) ([]dlqdom.DLQRecord, error) {
	return nil, nil
}

// plainOpener returns the "sealed" value unchanged, so a test needs no key.
type plainOpener struct{}

func (plainOpener) Open(sealed string) (string, error) { return sealed, nil }

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
}

func activeSub(callbackURL string) *domwh.Subscription {
	return &domwh.Subscription{
		SubscriptionID:      "sub-1",
		TenantID:            "tenant-1",
		DataResidencyRegion: "us-east-1",
		CallbackURL:         callbackURL,
		Status:              domwh.StatusActive,
		SecretCiphertext:    "whsec_plain_for_test",
	}
}

func queuedDelivery() domwh.Delivery {
	d := domwh.NewDelivery("sub-1", "tenant-1", "us-east-1", "evt_1",
		"billing.invoice.generated.v1", `{"event_id":"evt_1"}`, "corr-1")
	d.DeliveryID = "del_1"
	return *d
}

// ─── Tests ────────────────────────────────────────────────────────────────────

func TestDispatcher_SignsAndDelivers(t *testing.T) {
	var gotSig, gotEventID, gotAttempt string
	var body []byte

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSig = r.Header.Get(domwh.SignatureHeader)
		gotEventID = r.Header.Get(domwh.EventIDHeader)
		gotAttempt = r.Header.Get("X-ZoikoNex-Attempt")
		body, _ = readAll(r)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	subs := &fakeSubRepo{sub: activeSub(srv.URL)}
	deliveries := &fakeDeliveryRepo{queue: []domwh.Delivery{queuedDelivery()}}
	d := NewDispatcher(subs, deliveries, &fakeDLQ{}, plainOpener{}, srv.Client(), testLogger(),
		DefaultDispatcherConfig(), func() string { return "dlq-1" })

	if _, err := d.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}

	if gotSig == "" {
		t.Fatal("no signature header was sent")
	}
	// The receiver must be able to verify with the same code we publish to them.
	if err := domwh.Verify("whsec_plain_for_test", body, gotSig, time.Now(), domwh.DefaultSignatureTolerance); err != nil {
		t.Fatalf("the signature we sent does not verify: %v", err)
	}
	if gotEventID != "evt_1" {
		t.Errorf("event id header = %q", gotEventID)
	}
	if gotAttempt != "1" {
		t.Errorf("attempt header = %q, want 1", gotAttempt)
	}

	if len(deliveries.updates) != 1 || deliveries.updates[0].Status != domwh.DeliveryDelivered {
		t.Fatalf("expected the delivery to be marked DELIVERED, got %+v", deliveries.updates)
	}
	if len(subs.outcomes) != 1 || !subs.outcomes[0] {
		t.Error("success was not recorded against the subscription")
	}
}

func TestDispatcher_RetriesThenDeadLetters(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	del := queuedDelivery()
	del.MaxAttempts = 2

	subs := &fakeSubRepo{sub: activeSub(srv.URL)}
	deliveries := &fakeDeliveryRepo{queue: []domwh.Delivery{del}}
	dlq := &fakeDLQ{}
	d := NewDispatcher(subs, deliveries, dlq, plainOpener{}, srv.Client(), testLogger(),
		DefaultDispatcherConfig(), func() string { return "dlq-1" })

	// First attempt: fails, schedules a retry.
	if _, err := d.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if len(deliveries.updates) != 1 || deliveries.updates[0].Status != domwh.DeliveryFailed {
		t.Fatalf("expected FAILED after attempt 1, got %+v", deliveries.updates)
	}
	if len(dlq.enqueued) != 0 {
		t.Fatal("dead-lettered too early")
	}

	// Re-queue the failed row and run again to exhaust the budget.
	failed := deliveries.updates[0]
	deliveries.queue = append(deliveries.queue, failed)
	if _, err := d.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce 2: %v", err)
	}

	last := deliveries.updates[len(deliveries.updates)-1]
	if last.Status != domwh.DeliveryDeadLettered {
		t.Fatalf("expected DEAD_LETTERED, got %s", last.Status)
	}
	if len(dlq.enqueued) != 1 {
		t.Fatalf("expected one DLQ record, got %d", len(dlq.enqueued))
	}
	if dlq.enqueued[0].EventType != "WebhookDeliveryFailed" {
		t.Errorf("unexpected DLQ event type %q", dlq.enqueued[0].EventType)
	}
	if last.DLQID != "dlq-1" {
		t.Errorf("the DLQ id was not recorded on the delivery, got %q", last.DLQID)
	}
}

// A 4xx will not change on retry, so the remaining budget must not be spent.
func TestDispatcher_NonRetryableStatusShortCircuits(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()

	del := queuedDelivery()
	del.MaxAttempts = 6

	deliveries := &fakeDeliveryRepo{queue: []domwh.Delivery{del}}
	dlq := &fakeDLQ{}
	d := NewDispatcher(&fakeSubRepo{sub: activeSub(srv.URL)}, deliveries, dlq, plainOpener{},
		srv.Client(), testLogger(), DefaultDispatcherConfig(), func() string { return "dlq-1" })

	if _, err := d.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if atomic.LoadInt32(&calls) != 1 {
		t.Fatalf("expected exactly one attempt, got %d", calls)
	}
	last := deliveries.updates[len(deliveries.updates)-1]
	if last.Status != domwh.DeliveryDeadLettered {
		t.Fatalf("a 400 should terminate immediately, got %s after %d attempts", last.Status, last.Attempts)
	}
	if len(dlq.enqueued) != 1 {
		t.Error("expected the terminated delivery to reach the DLQ for inspection")
	}
}

// A paused subscription must hold its backlog rather than burning attempts, so
// resuming it resumes delivery.
func TestDispatcher_HoldsDeliveriesForPausedSubscription(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	sub := activeSub(srv.URL)
	sub.Status = domwh.StatusPaused

	deliveries := &fakeDeliveryRepo{queue: []domwh.Delivery{queuedDelivery()}}
	d := NewDispatcher(&fakeSubRepo{sub: sub}, deliveries, &fakeDLQ{}, plainOpener{},
		srv.Client(), testLogger(), DefaultDispatcherConfig(), func() string { return "dlq-1" })

	if _, err := d.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if atomic.LoadInt32(&calls) != 0 {
		t.Fatal("a paused subscription still received a delivery")
	}
	last := deliveries.updates[len(deliveries.updates)-1]
	if last.Status != domwh.DeliveryPending {
		t.Fatalf("expected the delivery to be held PENDING, got %s", last.Status)
	}
	if last.Attempts != 0 {
		t.Fatalf("holding a delivery must not consume an attempt, got %d", last.Attempts)
	}
}

// One tenant's dead endpoint must not generate unbounded work forever.
func TestDispatcher_AutoPausesAfterConsecutiveFailures(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	subs := &fakeSubRepo{sub: activeSub(srv.URL)}
	deliveries := &fakeDeliveryRepo{queue: []domwh.Delivery{queuedDelivery()}}
	cfg := DefaultDispatcherConfig()
	cfg.PauseAfterFailures = 1

	d := NewDispatcher(subs, deliveries, &fakeDLQ{}, plainOpener{}, srv.Client(), testLogger(),
		cfg, func() string { return "dlq-1" })

	if _, err := d.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if !subs.paused {
		t.Fatal("expected the subscription to be auto-paused after reaching the failure threshold")
	}
}

// A secret that cannot be opened (bad or rotated encryption key) must be recorded
// as a failure, not crash the worker or silently drop the event.
func TestDispatcher_HandlesUnopenableSecret(t *testing.T) {
	deliveries := &fakeDeliveryRepo{queue: []domwh.Delivery{queuedDelivery()}}
	subs := &fakeSubRepo{sub: activeSub("https://tenant.example.com/hooks")}

	d := NewDispatcher(subs, deliveries, &fakeDLQ{}, failingOpener{}, http.DefaultClient, testLogger(),
		DefaultDispatcherConfig(), func() string { return "dlq-1" })

	if _, err := d.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if len(deliveries.updates) != 1 {
		t.Fatalf("expected the failure to be persisted, got %d updates", len(deliveries.updates))
	}
	if len(subs.reasons) != 1 || subs.reasons[0] == "" {
		t.Error("expected a failure reason to be recorded on the subscription")
	}
}

type failingOpener struct{}

func (failingOpener) Open(string) (string, error) {
	return "", errOpen
}

var errOpen = &openError{}

type openError struct{}

func (*openError) Error() string { return "cannot open sealed secret" }

// ─── Fan-out ──────────────────────────────────────────────────────────────────

func TestFanout_IsIdempotentOnEventID(t *testing.T) {
	subs := &fakeSubRepo{sub: activeSub("https://tenant.example.com/hooks")}
	deliveries := &fakeDeliveryRepo{}
	f := NewFanoutUsecase(subs, deliveries, testLogger(), func() string { return "id" })

	ev := Event{EventID: "evt_42", EventType: "billing.invoice.generated.v1", TenantID: "tenant-1"}

	first, err := f.Publish(context.Background(), ev)
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if first.Queued != 1 || first.Matched != 1 {
		t.Fatalf("expected 1 matched and 1 queued, got %+v", first)
	}

	// Replaying the same event must not queue a second delivery.
	second, err := f.Publish(context.Background(), ev)
	if err != nil {
		t.Fatalf("Publish (replay): %v", err)
	}
	if second.Queued != 0 || second.AlreadyQueued != 1 {
		t.Fatalf("replay queued a duplicate: %+v", second)
	}
}

func TestFanout_RequiresEventTypeAndTenant(t *testing.T) {
	f := NewFanoutUsecase(&fakeSubRepo{}, &fakeDeliveryRepo{}, testLogger(), func() string { return "id" })

	if _, err := f.Publish(context.Background(), Event{TenantID: "t"}); err == nil {
		t.Error("expected a missing event_type to be rejected")
	}
	if _, err := f.Publish(context.Background(), Event{EventType: "x"}); err == nil {
		t.Error("expected a missing tenant_id to be rejected")
	}
}

func TestFanout_NoSubscriptionsIsNotAnError(t *testing.T) {
	f := NewFanoutUsecase(&fakeSubRepo{sub: nil}, &fakeDeliveryRepo{}, testLogger(), func() string { return "id" })
	res, err := f.Publish(context.Background(), Event{EventType: "x.y.v1", TenantID: "tenant-1"})
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if res.Matched != 0 || res.Queued != 0 {
		t.Fatalf("expected nothing queued, got %+v", res)
	}
}

// readAll is a tiny helper so the test does not depend on io in several places.
func readAll(r *http.Request) ([]byte, error) {
	buf := make([]byte, r.ContentLength)
	if r.ContentLength <= 0 {
		return nil, nil
	}
	n, err := r.Body.Read(buf)
	if n > 0 {
		return buf[:n], nil
	}
	return nil, err
}
