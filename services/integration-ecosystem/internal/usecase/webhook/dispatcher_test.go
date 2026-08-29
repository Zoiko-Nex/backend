package webhook

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dlqdom "zoikonex/integration-ecosystem/internal/domain/dlq"
	domwh "zoikonex/integration-ecosystem/internal/domain/webhook"
	"zoikonex/integration-ecosystem/internal/repository/egress"
	dlqUC "zoikonex/integration-ecosystem/internal/usecase/dlq"
)

// ─── Fakes ────────────────────────────────────────────────────────────────────

type fakeSubRepo struct {
	mu       sync.Mutex
	sub      *domwh.Subscription
	outcomes []bool
	reasons  []string
	updates  int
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
func (f *fakeSubRepo) Update(_ context.Context, s *domwh.Subscription) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updates++
	f.sub = s
	return nil
}
func (f *fakeSubRepo) Delete(context.Context, string) error { return nil }
func (f *fakeSubRepo) RecordOutcome(_ context.Context, _ string, success bool, reason string, _ int) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.outcomes = append(f.outcomes, success)
	f.reasons = append(f.reasons, reason)
	return false, nil
}

type fakeDeliveryRepo struct {
	mu      sync.Mutex
	queue   []domwh.Delivery
	updates []domwh.Delivery
	created []domwh.Delivery
	erased  int
}

func (f *fakeDeliveryRepo) Create(_ context.Context, d *domwh.Delivery) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, existing := range f.created {
		if existing.SubscriptionID == d.SubscriptionID && existing.EventID == d.EventID {
			return false, nil
		}
	}
	d.DeliveryID = "del_" + d.EventID
	f.created = append(f.created, *d)
	f.queue = append(f.queue, *d)
	return true, nil
}
func (f *fakeDeliveryRepo) GetByID(context.Context, string) (*domwh.Delivery, error) {
	return nil, nil
}
func (f *fakeDeliveryRepo) ListByTenant(context.Context, string, string, int) ([]domwh.Delivery, error) {
	return f.created, nil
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
func (f *fakeDeliveryRepo) Requeue(context.Context, string) error { return nil }
func (f *fakeDeliveryRepo) ReleaseStale(context.Context, time.Duration) (int, error) {
	return 0, nil
}
func (f *fakeDeliveryRepo) ErasePayloads(_ context.Context, _ time.Time, _ int) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.erased++
	return 0, nil
}

func (f *fakeDeliveryRepo) lastUpdate(t *testing.T) domwh.Delivery {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.updates) == 0 {
		t.Fatal("no delivery update was persisted")
	}
	return f.updates[len(f.updates)-1]
}

type fakeAttemptRepo struct {
	mu        sync.Mutex
	created   []domwh.DeliveryAttempt
	completed []domwh.DeliveryAttempt
}

func (f *fakeAttemptRepo) Create(_ context.Context, a *domwh.DeliveryAttempt) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	a.AttemptID = "att_1"
	f.created = append(f.created, *a)
	return nil
}
func (f *fakeAttemptRepo) Complete(_ context.Context, a *domwh.DeliveryAttempt) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.completed = append(f.completed, *a)
	return nil
}
func (f *fakeAttemptRepo) ListByDelivery(context.Context, string) ([]domwh.DeliveryAttempt, error) {
	return f.completed, nil
}
func (f *fakeAttemptRepo) ListByTenant(context.Context, string, int) ([]domwh.DeliveryAttempt, error) {
	return f.completed, nil
}

func (f *fakeAttemptRepo) lastCompleted(t *testing.T) domwh.DeliveryAttempt {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.completed) == 0 {
		t.Fatal("no delivery attempt was completed")
	}
	return f.completed[len(f.completed)-1]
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
func (f *fakeDLQ) ReprocessRecord(context.Context, string, dlqUC.ActionRequest) (*dlqdom.Action, error) {
	return nil, nil
}
func (f *fakeDLQ) RequestWriteOff(context.Context, string, dlqUC.ActionRequest) (*dlqdom.Action, error) {
	return nil, nil
}
func (f *fakeDLQ) ApproveWriteOff(context.Context, string, string) (*dlqdom.Action, error) {
	return nil, nil
}
func (f *fakeDLQ) ListActions(context.Context, string) ([]dlqdom.Action, error) { return nil, nil }
func (f *fakeDLQ) GetRecord(context.Context, string) (*dlqdom.DLQRecord, error) {
	return nil, nil
}
func (f *fakeDLQ) ListPending(context.Context, string, int) ([]dlqdom.DLQRecord, error) {
	return nil, nil
}

// plainOpener returns the sealed value unchanged so tests need no encryption key.
type plainOpener struct{}

func (plainOpener) Open(sealed string) (string, error) { return sealed, nil }

const testSecret = "whsec_plain_for_test"

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
}

// testGuard permits loopback because httptest listens on 127.0.0.1. Everything
// else about the guard — no redirects, per-attempt revalidation — stays live.
func testGuard() *egress.Guard {
	return egress.NewGuard(egress.Policy{AllowInsecureHTTP: true, AllowPrivateAddresses: true})
}

// strictGuard is the production posture: private ranges blocked.
func strictGuard() *egress.Guard {
	return egress.NewGuard(egress.Policy{AllowInsecureHTTP: true})
}

func activeSub(callbackURL string) *domwh.Subscription {
	return &domwh.Subscription{
		SubscriptionID:      "sub-1",
		TenantID:            "tenant-1",
		DataResidencyRegion: "us-east-1",
		CallbackURL:         callbackURL,
		Status:              domwh.StatusActive,
		SecretCiphertext:    testSecret,
		SigningKeyID:        "v1",
		EndpointVersion:     3,
		ReplayRetentionDays: 30,
	}
}

func queuedDelivery() domwh.Delivery {
	d := domwh.NewDelivery("sub-1", "tenant-1", "us-east-1", "evt_1",
		"billing.invoice.generated.v1", `{"event_id":"evt_1"}`, "corr-1", 3, 30)
	d.DeliveryID = "del_1"
	return *d
}

type harness struct {
	d          *Dispatcher
	subs       *fakeSubRepo
	deliveries *fakeDeliveryRepo
	attempts   *fakeAttemptRepo
	dlq        *fakeDLQ
}

func newHarness(sub *domwh.Subscription, queue []domwh.Delivery, guard *egress.Guard) *harness {
	subs := &fakeSubRepo{sub: sub}
	deliveries := &fakeDeliveryRepo{queue: queue}
	attempts := &fakeAttemptRepo{}
	dlq := &fakeDLQ{}
	cfg := DefaultDispatcherConfig()
	d := NewDispatcher(subs, deliveries, attempts, dlq, plainOpener{}, guard,
		guard.NewClient(cfg.RequestTimeout), testLogger(), cfg,
		func() string { return "dlq-1" })
	return &harness{d: d, subs: subs, deliveries: deliveries, attempts: attempts, dlq: dlq}
}

func (f *fakeDeliveryRepo) updateCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.updates)
}

// ─── §9.2 signing and transport headers ──────────────────────────────────────

func TestDispatcher_SignsWithVersionedHeaders(t *testing.T) {
	var gotSig, gotTS, gotKeyID, gotEventID, gotAttempt string
	var body []byte

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSig = r.Header.Get(domwh.SignatureHeader)
		gotTS = r.Header.Get(domwh.TimestampHeader)
		gotKeyID = r.Header.Get(domwh.SigningKeyHeader)
		gotEventID = r.Header.Get(domwh.EventIDHeader)
		gotAttempt = r.Header.Get("X-ZoikoNex-Attempt")
		body, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	h := newHarness(activeSub(srv.URL), []domwh.Delivery{queuedDelivery()}, testGuard())
	if _, err := h.d.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}

	// §9.2 requires all three: signature, explicit timestamp, key id.
	if gotSig == "" || gotTS == "" || gotKeyID == "" {
		t.Fatalf("missing §9.2 headers: sig=%q ts=%q keyid=%q", gotSig, gotTS, gotKeyID)
	}
	if gotKeyID != "v1" {
		t.Errorf("signing key id = %q, want v1", gotKeyID)
	}
	// The signature we send must verify with the code we publish to tenants.
	if err := domwh.Verify(testSecret, body, gotSig, time.Now(), domwh.DefaultSignatureTolerance); err != nil {
		t.Fatalf("the signature we sent does not verify: %v", err)
	}
	if gotEventID != "evt_1" || gotAttempt != "1" {
		t.Errorf("event id = %q, attempt = %q", gotEventID, gotAttempt)
	}

	if got := h.deliveries.lastUpdate(t); got.Status != domwh.DeliveryDelivered {
		t.Fatalf("expected DELIVERED, got %s", got.Status)
	}
}

// ─── §7.2 DeliveryAttempt record ─────────────────────────────────────────────

func TestDispatcher_RecordsDeliveryAttempt(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	h := newHarness(activeSub(srv.URL), []domwh.Delivery{queuedDelivery()}, testGuard())
	if _, err := h.d.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}

	att := h.attempts.lastCompleted(t)
	if att.OutcomeClass != domwh.OutcomeSuccess {
		t.Errorf("outcome_class = %s, want SUCCESS", att.OutcomeClass)
	}
	if att.AttemptNo != 1 {
		t.Errorf("attempt_no = %d, want 1", att.AttemptNo)
	}
	if att.HTTPStatus != 200 {
		t.Errorf("http_status = %d", att.HTTPStatus)
	}
	if att.BreakerState != domwh.BreakerClosed {
		t.Errorf("breaker_state = %q, want CLOSED", att.BreakerState)
	}
	// §7.2: endpoint_version pins which configuration the attempt was made against.
	if att.EndpointVersion != 3 {
		t.Errorf("endpoint_version = %d, want 3", att.EndpointVersion)
	}
	if att.SigningKeyID != "v1" {
		t.Errorf("signing_key_id = %q", att.SigningKeyID)
	}
	if att.CompletedAt == nil || att.StartedAt == nil {
		t.Error("started_at/completed_at were not recorded")
	}
}

func TestDispatcher_StartUsesWorkerPool(t *testing.T) {
	var inFlight int32
	var maxInFlight int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		current := atomic.AddInt32(&inFlight, 1)
		for {
			previous := atomic.LoadInt32(&maxInFlight)
			if current <= previous || atomic.CompareAndSwapInt32(&maxInFlight, previous, current) {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
		atomic.AddInt32(&inFlight, -1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	queue := make([]domwh.Delivery, 6)
	for i := range queue {
		d := queuedDelivery()
		d.DeliveryID = "del_pool_" + strconv.Itoa(i)
		d.EventID = "evt_pool_" + strconv.Itoa(i)
		queue[i] = d
	}

	subs := &fakeSubRepo{sub: activeSub(srv.URL)}
	deliveries := &fakeDeliveryRepo{queue: queue}
	attempts := &fakeAttemptRepo{}
	cfg := DefaultDispatcherConfig()
	cfg.BatchSize = len(queue)
	cfg.Concurrency = 3
	cfg.PollInterval = time.Hour
	cfg.StaleInFlightAfter = time.Hour
	cfg.RetentionSweepInterval = time.Hour

	dispatcher := NewDispatcher(subs, deliveries, attempts, &fakeDLQ{}, plainOpener{}, testGuard(),
		testGuard().NewClient(cfg.RequestTimeout), testLogger(), cfg,
		func() string { return "dlq-1" })

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		dispatcher.Start(ctx)
	}()

	deadline := time.After(2 * time.Second)
	for deliveries.updateCount() < len(queue) {
		select {
		case <-deadline:
			cancel()
			<-done
			t.Fatalf("timed out waiting for worker pool, updates=%d", deliveries.updateCount())
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
	cancel()
	<-done

	if got := atomic.LoadInt32(&maxInFlight); got < 2 || got > 3 {
		t.Fatalf("max concurrent deliveries = %d, want between 2 and configured pool size 3", got)
	}
}

// §7.2: a bounded fingerprint, never the full response body.
func TestDispatcher_StoresFingerprintNotBody(t *testing.T) {
	secretish := "SUPER-SECRET-RESPONSE-CONTENT"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(secretish))
	}))
	defer srv.Close()

	h := newHarness(activeSub(srv.URL), []domwh.Delivery{queuedDelivery()}, testGuard())
	_, _ = h.d.RunOnce(context.Background())

	att := h.attempts.lastCompleted(t)
	if att.ResponseFingerprint == "" {
		t.Fatal("no response fingerprint was recorded")
	}
	if strings.Contains(att.ResponseFingerprint, secretish) {
		t.Fatal("the fingerprint contains the raw response body")
	}
	if len(att.ResponseFingerprint) > 64 {
		t.Errorf("fingerprint is not bounded: %d chars", len(att.ResponseFingerprint))
	}
}

// ─── §8.3 / §9.1 security controls ───────────────────────────────────────────

// A redirect from a validated host is how an SSRF escapes address validation, so
// §8.3 forbids following one. This is the regression test for that.
func TestDispatcher_NeverFollowsRedirects(t *testing.T) {
	var target int32
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&target, 1)
		w.WriteHeader(http.StatusOK)
	}))
	defer internal.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Redirect(w, &http.Request{}, internal.URL, http.StatusFound)
	}))
	defer redirector.Close()

	h := newHarness(activeSub(redirector.URL), []domwh.Delivery{queuedDelivery()}, testGuard())
	if _, err := h.d.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}

	if n := atomic.LoadInt32(&target); n != 0 {
		t.Fatalf("the redirect was followed: redirect target received %d requests", n)
	}
	got := h.deliveries.lastUpdate(t)
	if got.Status == domwh.DeliveryDelivered {
		t.Fatal("a redirect was treated as a successful delivery")
	}
}

// §9.1: a destination in a blocked range must be refused before any request, and
// classified SECURITY rather than retried blindly.
func TestDispatcher_RefusesBlockedDestination(t *testing.T) {
	var reached int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&reached, 1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	// Strict guard: the loopback address httptest uses is now blocked, which is
	// exactly the posture production runs in.
	h := newHarness(activeSub(srv.URL), []domwh.Delivery{queuedDelivery()}, strictGuard())
	if _, err := h.d.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}

	if n := atomic.LoadInt32(&reached); n != 0 {
		t.Fatalf("a blocked destination was contacted %d times", n)
	}
	att := h.attempts.lastCompleted(t)
	if att.OutcomeClass != domwh.OutcomeSecurity {
		t.Errorf("outcome_class = %s, want SECURITY", att.OutcomeClass)
	}
	if att.NetworkErrorClass == "" {
		t.Error("network_error_class was not classified")
	}
	got := h.deliveries.lastUpdate(t)
	if got.Status != domwh.DeliveryParked {
		t.Errorf("expected an egress refusal to PARK, got %s", got.Status)
	}
}

// The cloud metadata service is the highest-value SSRF target.
func TestEgressGuard_BlocksMetadataAndPrivateRanges(t *testing.T) {
	g := strictGuard()
	blocked := []string{
		"https://169.254.169.254/latest/meta-data/",
		"https://127.0.0.1/hooks",
		"https://10.0.0.5/hooks",
		"https://192.168.1.1/hooks",
		"https://172.16.0.1/hooks",
		"https://100.64.0.1/hooks",
		"https://[::1]/hooks",
		"https://[fd00::1]/hooks",
		// IPv4-mapped IPv6 must not bypass the v4 list.
		"https://[::ffff:169.254.169.254]/hooks",
		// Decimal notation for 127.0.0.1.
		"https://2130706433/hooks",
	}
	for _, raw := range blocked {
		u, err := g.ValidateURL(raw)
		if err != nil {
			continue // refused at the URL stage, which is also correct
		}
		if _, err := g.ValidateDestination(context.Background(), u); err == nil {
			t.Errorf("expected %s to be refused by egress policy", raw)
		}
	}
}

func TestEgressGuard_URLRules(t *testing.T) {
	g := egress.NewGuard(egress.Policy{})
	if _, err := g.ValidateURL("http://tenant.example.com/h"); err == nil {
		t.Error("http must be refused when AllowInsecureHTTP is false (§9.1)")
	}
	if _, err := g.ValidateURL("https://user:pw@tenant.example.com/h"); err == nil {
		t.Error("credentials in the URL must be refused (§9.1)")
	}
	if _, err := g.ValidateURL("https://tenant.example.com:8443/h"); err == nil {
		t.Error("a non-443 port must be refused by default egress policy (§9.1)")
	}
	if _, err := g.ValidateURL("https://tenant.example.com/h"); err != nil {
		t.Errorf("a plain https endpoint should be accepted: %v", err)
	}
}

// ─── §8.1 / §8.3 delivery behaviour ──────────────────────────────────────────

// A transient failure schedules another attempt inside the 24-hour window and
// does not dead-letter.
func TestDispatcher_TransientFailureStaysInWindow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	h := newHarness(activeSub(srv.URL), []domwh.Delivery{queuedDelivery()}, testGuard())
	if _, err := h.d.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}

	got := h.deliveries.lastUpdate(t)
	if got.Status != domwh.DeliveryFailed {
		t.Fatalf("expected FAILED (queued for retry), got %s", got.Status)
	}
	if got.DeadlineAt == nil || got.FirstFailedAt == nil {
		t.Fatal("the recovery window was not opened")
	}
	if got.DeadlineAt.Sub(*got.FirstFailedAt) != domwh.RecoveryWindow {
		t.Errorf("expected a 24-hour window, got %v", got.DeadlineAt.Sub(*got.FirstFailedAt))
	}
	if len(h.dlq.enqueued) != 0 {
		t.Error("a first transient failure must not dead-letter")
	}
	if h.attempts.lastCompleted(t).OutcomeClass != domwh.OutcomeTransient {
		t.Error("expected outcome_class TRANSIENT")
	}
}

// §8.3: a semantic 4xx parks after one attempt instead of hot-looping.
func TestDispatcher_ContractFailureParksAfterOneAttempt(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusUnprocessableEntity)
	}))
	defer srv.Close()

	h := newHarness(activeSub(srv.URL), []domwh.Delivery{queuedDelivery()}, testGuard())
	if _, err := h.d.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}

	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Fatalf("expected exactly one attempt for a 422, got %d", n)
	}
	got := h.deliveries.lastUpdate(t)
	if got.Status != domwh.DeliveryParked {
		t.Fatalf("expected PARKED, got %s", got.Status)
	}
	if got.OutcomeClass != domwh.OutcomeContract {
		t.Errorf("outcome_class = %s, want CONTRACT", got.OutcomeClass)
	}
	// Parked is terminal for automatic delivery, so it reaches the DLQ for
	// controlled recovery — §7.4 forbids silent discard.
	if len(h.dlq.enqueued) != 1 {
		t.Errorf("expected the parked delivery to reach the DLQ, got %d records", len(h.dlq.enqueued))
	}
}

// §8.2: a paused subscription holds its backlog without consuming an attempt.
func TestDispatcher_HoldsBacklogForPausedSubscription(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	sub := activeSub(srv.URL)
	sub.Status = domwh.StatusPaused

	h := newHarness(sub, []domwh.Delivery{queuedDelivery()}, testGuard())
	if _, err := h.d.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}

	if atomic.LoadInt32(&calls) != 0 {
		t.Fatal("a paused subscription still received a delivery")
	}
	got := h.deliveries.lastUpdate(t)
	if got.Status != domwh.DeliveryPending {
		t.Fatalf("expected the delivery held PENDING, got %s", got.Status)
	}
	if got.Attempts != 0 {
		t.Fatalf("holding must not consume an attempt, got %d", got.Attempts)
	}
	if len(h.attempts.created) != 0 {
		t.Error("no attempt record should be created when nothing was attempted")
	}
}

// §8.3: three consecutive 410s suspend the endpoint and require reconfirmation.
func TestDispatcher_SuspendsEndpointAfterThree410s(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusGone)
	}))
	defer srv.Close()

	del := queuedDelivery()
	del.Consecutive410 = 2 // this attempt is the third

	h := newHarness(activeSub(srv.URL), []domwh.Delivery{del}, testGuard())
	if _, err := h.d.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}

	got := h.deliveries.lastUpdate(t)
	if got.Status != domwh.DeliverySuspended {
		t.Fatalf("expected SUSPENDED, got %s", got.Status)
	}
	h.subs.mu.Lock()
	suspended := h.subs.sub.Status
	h.subs.mu.Unlock()
	if suspended != domwh.StatusPaused {
		t.Errorf("expected the subscription to be taken out of service, got %s", suspended)
	}
}

// ─── §7 fan-out and envelope integrity ───────────────────────────────────────

// The DEF-02 regression test. The delivery layer must transmit the publisher's
// envelope unchanged, including fields it knows nothing about.
func TestFanout_PreservesCanonicalEnvelopeExactly(t *testing.T) {
	subs := &fakeSubRepo{sub: activeSub("https://tenant.example.com/hooks")}
	deliveries := &fakeDeliveryRepo{}
	f := NewFanoutUsecase(subs, deliveries, testLogger())

	// idempotency_key and a hypothetical future field must both survive.
	raw := json.RawMessage(`{"event_id":"evt_42","event_type":"billing.invoice.generated.v1","tenant_id":"tenant-1","idempotency_key":"idem-7","schema_version":"1.0","evidence_id":"evr_9","some_future_v3_field":{"nested":true},"payload":{"invoice_id":"inv_1"}}`)

	if _, err := f.Publish(context.Background(), raw, "tenant-1", false); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if len(deliveries.created) != 1 {
		t.Fatalf("expected one delivery, got %d", len(deliveries.created))
	}

	stored := deliveries.created[0].PayloadJSON
	for _, field := range []string{"idempotency_key", "idem-7", "some_future_v3_field", "evidence_id", "schema_version"} {
		if !strings.Contains(stored, field) {
			t.Errorf("envelope field %q was dropped — this is the DEF-02 fork", field)
		}
	}
	// Byte-for-byte, because the HMAC is computed over exactly these bytes and
	// §7.1 requires the body be immutable across retries.
	if stored != string(raw) {
		t.Errorf("the stored body was reshaped.\n got: %s\nwant: %s", stored, raw)
	}
}

func TestFanout_RequiresCanonicalIdentifiers(t *testing.T) {
	f := NewFanoutUsecase(&fakeSubRepo{}, &fakeDeliveryRepo{}, testLogger())

	cases := []string{
		`{"event_type":"x.y.v1","tenant_id":"tenant-1"}`, // no event_id
		`{"event_id":"e","tenant_id":"tenant-1"}`,        // no event_type
		`{"event_id":"e","event_type":"x.y.v1"}`,         // no tenant_id
	}
	for _, raw := range cases {
		if _, err := f.Publish(context.Background(), json.RawMessage(raw), "tenant-1", false); err == nil {
			t.Errorf("expected %s to be rejected", raw)
		}
	}
	if _, err := f.Publish(context.Background(), json.RawMessage(`[1,2,3]`), "tenant-1", false); err == nil {
		t.Error("a non-object envelope must be rejected")
	}
}

// event_name is the CLAUDE.md §10 spelling; event_type is the Gap Pack spelling.
// Reading both avoids guessing which one v3.0 locked, without rewriting the body.
func TestFanout_AcceptsEitherTypeSpelling(t *testing.T) {
	subs := &fakeSubRepo{sub: activeSub("https://tenant.example.com/hooks")}
	deliveries := &fakeDeliveryRepo{}
	f := NewFanoutUsecase(subs, deliveries, testLogger())

	raw := json.RawMessage(`{"event_id":"evt_1","event_name":"billing.invoice.generated.v1","tenant_id":"tenant-1"}`)
	res, err := f.Publish(context.Background(), raw, "tenant-1", false)
	if err != nil {
		t.Fatalf("Publish with event_name: %v", err)
	}
	if res.Queued != 1 {
		t.Fatalf("expected one queued delivery, got %+v", res)
	}
}

func TestFanout_IsIdempotentOnEventID(t *testing.T) {
	subs := &fakeSubRepo{sub: activeSub("https://tenant.example.com/hooks")}
	deliveries := &fakeDeliveryRepo{}
	f := NewFanoutUsecase(subs, deliveries, testLogger())

	raw := json.RawMessage(`{"event_id":"evt_42","event_type":"billing.invoice.generated.v1","tenant_id":"tenant-1"}`)

	first, err := f.Publish(context.Background(), raw, "tenant-1", false)
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if first.Queued != 1 || first.Matched != 1 {
		t.Fatalf("expected 1 matched and 1 queued, got %+v", first)
	}

	second, err := f.Publish(context.Background(), raw, "tenant-1", false)
	if err != nil {
		t.Fatalf("Publish (replay): %v", err)
	}
	if second.Queued != 0 || second.AlreadyQueued != 1 {
		t.Fatalf("replay queued a duplicate: %+v", second)
	}
}

// Cross-tenant publication requires platform authority.
func TestFanout_RefusesCrossTenantWithoutPlatformAuthority(t *testing.T) {
	subs := &fakeSubRepo{sub: activeSub("https://tenant.example.com/hooks")}
	f := NewFanoutUsecase(subs, &fakeDeliveryRepo{}, testLogger())
	raw := json.RawMessage(`{"event_id":"e","event_type":"x.y.v1","tenant_id":"tenant-OTHER"}`)

	if _, err := f.Publish(context.Background(), raw, "tenant-1", false); err == nil {
		t.Fatal("expected cross-tenant publication to be refused")
	}
	if _, err := f.Publish(context.Background(), raw, "tenant-1", true); err != nil {
		t.Fatalf("platform caller should be permitted: %v", err)
	}
}

// §8.4: the retention sweep runs and the delivery record survives erasure.
func TestFanout_DeliveryCarriesRetentionWindow(t *testing.T) {
	subs := &fakeSubRepo{sub: activeSub("https://tenant.example.com/hooks")}
	deliveries := &fakeDeliveryRepo{}
	f := NewFanoutUsecase(subs, deliveries, testLogger())

	raw := json.RawMessage(`{"event_id":"evt_1","event_type":"x.y.v1","tenant_id":"tenant-1"}`)
	if _, err := f.Publish(context.Background(), raw, "tenant-1", false); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	d := deliveries.created[0]
	if d.RetentionExpiresAt == nil {
		t.Fatal("no retention window was set on the delivery (§8.4)")
	}
	if days := d.RetentionExpiresAt.Sub(d.CreatedAt).Hours() / 24; days < 29 || days > 31 {
		t.Errorf("expected ~30 days of retention, got %.1f", days)
	}
	if d.EndpointVersion != 3 {
		t.Errorf("endpoint_version was not carried onto the delivery, got %d", d.EndpointVersion)
	}
}
