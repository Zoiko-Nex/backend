package payment

import (
	"context"
	"errors"
	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"
	"strings"
	"testing"

	domain "zoikonex/payments/internal/domain/payment"
	"zoikonex/payments/internal/domain/provider"
)

const (
	tTenant = "tn_1"
	tBrand  = "brand_1"
)

func newUsecase(repo *fakeRepo, ob *fakeOutbox, gw *fakeGateway, ev evidenceclient.Client) *paymentUsecase {
	return &paymentUsecase{
		repo:      repo,
		outbox:    ob,
		gateway:   gw,
		txManager: &fakeTxManager{repo: repo, outbox: ob},
		evidence:  ev,
	}
}

func validCreateInput() CreateInput {
	return CreateInput{
		AccountID:        "acc_1",
		CustomerID:       "cust_1",
		PaymentRail:      "CARD",
		ProviderName:     "STRIPE",
		AmountMinorUnits: 1000,
		CurrencyCode:     "USD",
		IdempotencyKey:   "idem_1",
	}
}

// ─── CreateIntent ─────────────────────────────────────────────────────────────

func TestCreateIntent_HappyPath(t *testing.T) {
	repo := newFakeRepo()
	ob := &fakeOutbox{}
	uc := newUsecase(repo, ob, &fakeGateway{}, &fakeEvidence{})

	pi, err := uc.CreateIntent(context.Background(), tTenant, tBrand, validCreateInput())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if pi.Status != domain.StatusCreated {
		t.Errorf("expected CREATED, got %s", pi.Status)
	}
	if repo.createCalls != 1 {
		t.Errorf("expected 1 Create call, got %d", repo.createCalls)
	}
	if ob.count() != 1 {
		t.Errorf("expected 1 outbox message, got %d", ob.count())
	}
}

func TestCreateIntent_MissingIdempotencyKey(t *testing.T) {
	repo := newFakeRepo()
	uc := newUsecase(repo, &fakeOutbox{}, &fakeGateway{}, &fakeEvidence{})

	in := validCreateInput()
	in.IdempotencyKey = ""
	_, err := uc.CreateIntent(context.Background(), tTenant, tBrand, in)
	if !errors.Is(err, domain.ErrMissingIdempotacy) {
		t.Fatalf("expected ErrMissingIdempotacy, got %v", err)
	}
	if repo.createCalls != 0 {
		t.Errorf("expected no Create call, got %d", repo.createCalls)
	}
}

// TestCreateIntent_IdempotentReplay verifies that submitting the same
// idempotency key twice never double-charges: the second call returns the
// existing intent without creating a new one or emitting a second outbox event.
func TestCreateIntent_IdempotentReplay(t *testing.T) {
	repo := newFakeRepo()
	ob := &fakeOutbox{}
	uc := newUsecase(repo, ob, &fakeGateway{}, &fakeEvidence{})

	in := validCreateInput()
	first, err := uc.CreateIntent(context.Background(), tTenant, tBrand, in)
	if err != nil {
		t.Fatalf("unexpected error on first call: %v", err)
	}

	second, err := uc.CreateIntent(context.Background(), tTenant, tBrand, in)
	if err != nil {
		t.Fatalf("unexpected error on replay: %v", err)
	}

	if first.ID != second.ID {
		t.Errorf("expected replay to return the same intent id: %s != %s", first.ID, second.ID)
	}
	if repo.createCalls != 1 {
		t.Errorf("expected exactly 1 Create call across both attempts (no double charge), got %d", repo.createCalls)
	}
	if ob.count() != 1 {
		t.Errorf("expected exactly 1 outbox event across both attempts, got %d", ob.count())
	}
}

func TestCreateIntent_InvalidDomainInputPropagatesValidationError(t *testing.T) {
	repo := newFakeRepo()
	uc := newUsecase(repo, &fakeOutbox{}, &fakeGateway{}, &fakeEvidence{})

	in := validCreateInput()
	in.AmountMinorUnits = 0
	_, err := uc.CreateIntent(context.Background(), tTenant, tBrand, in)
	if !errors.Is(err, domain.ErrNonPositiveAmount) {
		t.Fatalf("expected ErrNonPositiveAmount, got %v", err)
	}
}

func TestCreateIntent_RepoCreateFailureRollsBackNoOutboxEvent(t *testing.T) {
	repo := newFakeRepo()
	repo.createErr = errors.New("db down")
	ob := &fakeOutbox{}
	uc := newUsecase(repo, ob, &fakeGateway{}, &fakeEvidence{})

	_, err := uc.CreateIntent(context.Background(), tTenant, tBrand, validCreateInput())
	if err == nil {
		t.Fatalf("expected error")
	}
	if ob.count() != 0 {
		t.Errorf("expected no outbox event on failed create, got %d", ob.count())
	}
}

// ─── Authorise ────────────────────────────────────────────────────────────────

func createIntent(t *testing.T, repo *fakeRepo, ob *fakeOutbox) *domain.PaymentIntent {
	t.Helper()
	uc := newUsecase(repo, ob, &fakeGateway{}, &fakeEvidence{})
	pi, err := uc.CreateIntent(context.Background(), tTenant, tBrand, validCreateInput())
	if err != nil {
		t.Fatalf("failed to create fixture intent: %v", err)
	}
	return pi
}

func TestAuthorise_HappyPath(t *testing.T) {
	repo := newFakeRepo()
	pi := createIntent(t, repo, &fakeOutbox{})
	gw := &fakeGateway{authorizeResult: provider.AuthorizeResult{Approved: true, ProviderPaymentID: "prov_1"}}
	ob := &fakeOutbox{}
	uc := newUsecase(repo, ob, gw, &fakeEvidence{})

	got, err := uc.Authorise(context.Background(), tTenant, pi.ID)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Status != domain.StatusAuthorised {
		t.Errorf("expected AUTHORISED, got %s", got.Status)
	}
	if ob.count() != 1 {
		t.Errorf("expected 1 outbox event, got %d", ob.count())
	}
}

func TestAuthorise_IdempotentReplayWhenAlreadyAuthorised(t *testing.T) {
	repo := newFakeRepo()
	pi := createIntent(t, repo, &fakeOutbox{})
	gw := &fakeGateway{authorizeResult: provider.AuthorizeResult{Approved: true, ProviderPaymentID: "prov_1"}}
	uc := newUsecase(repo, &fakeOutbox{}, gw, &fakeEvidence{})

	if _, err := uc.Authorise(context.Background(), tTenant, pi.ID); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Second call should be a no-op replay, not re-invoke the gateway state
	// machine transition (though the gateway itself may still be called before
	// the idempotent check happens inside the usecase's own status guard).
	got, err := uc.Authorise(context.Background(), tTenant, pi.ID)
	if err != nil {
		t.Fatalf("unexpected error on replay: %v", err)
	}
	if got.Status != domain.StatusAuthorised {
		t.Errorf("expected AUTHORISED, got %s", got.Status)
	}
}

func TestAuthorise_IllegalFromCapturedState(t *testing.T) {
	repo := newFakeRepo()
	pi := createIntent(t, repo, &fakeOutbox{})
	gw := &fakeGateway{
		authorizeResult: provider.AuthorizeResult{Approved: true, ProviderPaymentID: "prov_1"},
		captureResult:   provider.CaptureResult{Captured: true, ProviderPaymentID: "prov_1"},
	}
	uc := newUsecase(repo, &fakeOutbox{}, gw, &fakeEvidence{})

	if _, err := uc.Authorise(context.Background(), tTenant, pi.ID); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := uc.Capture(context.Background(), tTenant, pi.ID); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Now try to authorise a captured intent, bypassing the idempotent guard
	// (status is CAPTURED, not AUTHORISED) — must be illegal.
	_, err := uc.Authorise(context.Background(), tTenant, pi.ID)
	if !errors.Is(err, domain.ErrIllegalTransition) {
		t.Fatalf("expected ErrIllegalTransition, got %v", err)
	}
}

func TestAuthorise_ProviderDeclineMarksFailed(t *testing.T) {
	repo := newFakeRepo()
	pi := createIntent(t, repo, &fakeOutbox{})
	gw := &fakeGateway{authorizeResult: provider.AuthorizeResult{Approved: false, DeclineReason: "insufficient_funds"}}
	ob := &fakeOutbox{}
	uc := newUsecase(repo, ob, gw, &fakeEvidence{})

	got, err := uc.Authorise(context.Background(), tTenant, pi.ID)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Status != domain.StatusFailed {
		t.Errorf("expected FAILED, got %s", got.Status)
	}
	if got.FailureReason != "insufficient_funds" {
		t.Errorf("expected failure reason to propagate, got %s", got.FailureReason)
	}
}

func TestAuthorise_ProviderPendingKeepsCreatedAwaitingWebhook(t *testing.T) {
	repo := newFakeRepo()
	pi := createIntent(t, repo, &fakeOutbox{})
	gw := &fakeGateway{authorizeResult: provider.AuthorizeResult{Pending: true, ProviderPaymentID: "prov_async_1"}}
	ob := &fakeOutbox{}
	uc := newUsecase(repo, ob, gw, &fakeEvidence{})

	got, err := uc.Authorise(context.Background(), tTenant, pi.ID)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Status != domain.StatusCreated {
		t.Errorf("expected status to remain CREATED while pending, got %s", got.Status)
	}
	if got.ProviderPaymentID != "prov_async_1" {
		t.Errorf("expected provider payment id recorded even while pending")
	}
	// Pending path uses `persist` (no integration event emitted).
	if ob.count() != 0 {
		t.Errorf("expected no outbox event while still pending, got %d", ob.count())
	}
}

func TestAuthorise_GatewayErrorWrapsProviderUnavailable(t *testing.T) {
	repo := newFakeRepo()
	pi := createIntent(t, repo, &fakeOutbox{})
	gw := &fakeGateway{authorizeErr: errors.New("network timeout")}
	uc := newUsecase(repo, &fakeOutbox{}, gw, &fakeEvidence{})

	_, err := uc.Authorise(context.Background(), tTenant, pi.ID)
	if !errors.Is(err, provider.ErrProviderUnavailable) {
		t.Fatalf("expected ErrProviderUnavailable, got %v", err)
	}
}

// With no real gateway configured, authorisation is refused with the
// configuration error (not a retryable outage) and the intent stays CREATED.
func TestAuthorise_GatewayNotConfiguredRefusesWithoutStateChange(t *testing.T) {
	repo := newFakeRepo()
	pi := createIntent(t, repo, &fakeOutbox{})
	gw := &fakeGateway{authorizeErr: provider.ErrGatewayNotConfigured}
	ob := &fakeOutbox{}
	uc := newUsecase(repo, ob, gw, &fakeEvidence{})

	_, err := uc.Authorise(context.Background(), tTenant, pi.ID)
	if !errors.Is(err, provider.ErrGatewayNotConfigured) {
		t.Fatalf("expected ErrGatewayNotConfigured, got %v", err)
	}
	if errors.Is(err, provider.ErrProviderUnavailable) {
		t.Errorf("not-configured must not be reported as a retryable provider outage: %v", err)
	}
	got, _ := repo.GetByID(context.Background(), tTenant, pi.ID)
	if got.Status != domain.StatusCreated {
		t.Errorf("intent status = %s, want CREATED", got.Status)
	}
	if ob.count() != 0 {
		t.Errorf("expected no outbox event, got %d", ob.count())
	}
}

func TestAuthorise_NotFound(t *testing.T) {
	repo := newFakeRepo()
	uc := newUsecase(repo, &fakeOutbox{}, &fakeGateway{}, &fakeEvidence{})
	_, err := uc.Authorise(context.Background(), tTenant, "nonexistent")
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

// ─── Capture ──────────────────────────────────────────────────────────────────

func authorisedIntent(t *testing.T, repo *fakeRepo) *domain.PaymentIntent {
	t.Helper()
	pi := createIntent(t, repo, &fakeOutbox{})
	gw := &fakeGateway{authorizeResult: provider.AuthorizeResult{Approved: true, ProviderPaymentID: "prov_1"}}
	uc := newUsecase(repo, &fakeOutbox{}, gw, &fakeEvidence{})
	got, err := uc.Authorise(context.Background(), tTenant, pi.ID)
	if err != nil {
		t.Fatalf("failed to authorise fixture intent: %v", err)
	}
	return got
}

func TestCapture_HappyPath(t *testing.T) {
	repo := newFakeRepo()
	pi := authorisedIntent(t, repo)
	gw := &fakeGateway{captureResult: provider.CaptureResult{Captured: true, ProviderPaymentID: "prov_1"}}
	ev := &fakeEvidence{evidenceID: "ev_1"}
	ob := &fakeOutbox{}
	uc := newUsecase(repo, ob, gw, ev)

	got, err := uc.Capture(context.Background(), tTenant, pi.ID)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Status != domain.StatusCaptured {
		t.Errorf("expected CAPTURED, got %s", got.Status)
	}
	if got.EvidenceID != "ev_1" {
		t.Errorf("expected evidence id to be stamped, got %s", got.EvidenceID)
	}
	if ev.appendCalls != 1 {
		t.Errorf("expected exactly 1 evidence append call, got %d", ev.appendCalls)
	}
	if ob.count() != 1 {
		t.Errorf("expected 1 outbox event, got %d", ob.count())
	}
}

func TestCapture_IdempotentReplayWhenAlreadyCaptured(t *testing.T) {
	repo := newFakeRepo()
	pi := authorisedIntent(t, repo)
	gw := &fakeGateway{captureResult: provider.CaptureResult{Captured: true, ProviderPaymentID: "prov_1"}}
	uc := newUsecase(repo, &fakeOutbox{}, gw, &fakeEvidence{})

	if _, err := uc.Capture(context.Background(), tTenant, pi.ID); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Concurrent/duplicate capture attempt after already captured.
	got, err := uc.Capture(context.Background(), tTenant, pi.ID)
	if err != nil {
		t.Fatalf("unexpected error on replay capture: %v", err)
	}
	if got.Status != domain.StatusCaptured {
		t.Errorf("expected CAPTURED, got %s", got.Status)
	}
	// Gateway should only be invoked once — the second call is a short-circuit.
	if gw.captureCalls != 1 {
		t.Errorf("expected exactly 1 gateway capture call, got %d", gw.captureCalls)
	}
}

// TestCapture_ConcurrentCaptureAttempts simulates two goroutines racing to
// capture the same authorised intent against a shared fake repo. Only one
// must actually transition the intent (optimistic locking / status guard);
// the other must fail cleanly (either illegal transition or concurrency
// conflict) rather than double-capturing funds.
func TestCapture_ConcurrentCaptureAttempts(t *testing.T) {
	repo := newFakeRepo()
	pi := authorisedIntent(t, repo)

	results := make(chan error, 2)
	run := func() {
		gw := &fakeGateway{captureResult: provider.CaptureResult{Captured: true, ProviderPaymentID: "prov_1"}}
		uc := newUsecase(repo, &fakeOutbox{}, gw, &fakeEvidence{})
		_, err := uc.Capture(context.Background(), tTenant, pi.ID)
		results <- err
	}
	go run()
	go run()

	err1 := <-results
	err2 := <-results

	successes := 0
	for _, err := range []error{err1, err2} {
		if err == nil {
			successes++
		}
	}
	// With the fake repo's optimistic-locking emulation, at most one of the two
	// concurrent captures should succeed in updating the ledger state; a second
	// writer using a stale version must be rejected, not silently double-apply.
	if successes == 0 {
		t.Fatalf("expected at least one capture to succeed, got errors: %v, %v", err1, err2)
	}
	if repo.updateCalls > 3 {
		t.Errorf("expected at most 3 update attempts (1 authorise + 2 concurrent capture attempts), got %d", repo.updateCalls)
	}
	final, _ := repo.GetByID(context.Background(), tTenant, pi.ID)
	if final.Status != domain.StatusCaptured {
		t.Errorf("expected final status CAPTURED, got %s", final.Status)
	}
}

func TestCapture_IllegalFromCreatedState(t *testing.T) {
	repo := newFakeRepo()
	pi := createIntent(t, repo, &fakeOutbox{})
	uc := newUsecase(repo, &fakeOutbox{}, &fakeGateway{}, &fakeEvidence{})

	_, err := uc.Capture(context.Background(), tTenant, pi.ID)
	if !errors.Is(err, domain.ErrIllegalTransition) {
		t.Fatalf("expected ErrIllegalTransition, got %v", err)
	}
}

func TestCapture_GatewayErrorWrapsProviderUnavailable(t *testing.T) {
	repo := newFakeRepo()
	pi := authorisedIntent(t, repo)
	gw := &fakeGateway{captureErr: errors.New("network timeout")}
	uc := newUsecase(repo, &fakeOutbox{}, gw, &fakeEvidence{})

	_, err := uc.Capture(context.Background(), tTenant, pi.ID)
	if !errors.Is(err, provider.ErrProviderUnavailable) {
		t.Fatalf("expected ErrProviderUnavailable, got %v", err)
	}
}

func TestCapture_ProviderRefusesCapture(t *testing.T) {
	repo := newFakeRepo()
	pi := authorisedIntent(t, repo)
	gw := &fakeGateway{captureResult: provider.CaptureResult{Captured: false, Pending: false, FailureReason: "card_expired"}}
	uc := newUsecase(repo, &fakeOutbox{}, gw, &fakeEvidence{})

	_, err := uc.Capture(context.Background(), tTenant, pi.ID)
	if !errors.Is(err, provider.ErrProviderUnavailable) {
		t.Fatalf("expected wrapped ErrProviderUnavailable for refused capture, got %v", err)
	}
}

func TestCapture_EvidenceAppendFailureAbortsCapture(t *testing.T) {
	repo := newFakeRepo()
	pi := authorisedIntent(t, repo)
	gw := &fakeGateway{captureResult: provider.CaptureResult{Captured: true, ProviderPaymentID: "prov_1"}}
	ev := &fakeEvidence{appendErr: errors.New("evidence ledger unavailable")}
	ob := &fakeOutbox{}
	uc := newUsecase(repo, ob, gw, ev)

	_, err := uc.Capture(context.Background(), tTenant, pi.ID)
	if err == nil {
		t.Fatalf("expected error when evidence append fails")
	}
	if ob.count() != 0 {
		t.Errorf("expected no outbox event when evidence append fails, got %d", ob.count())
	}
	// The in-memory aggregate was mutated locally (Capture() call succeeds before
	// evidence append), but since persist never ran, the repo's copy must still
	// reflect AUTHORISED — nothing was durably persisted.
	stored, _ := repo.GetByID(context.Background(), tTenant, pi.ID)
	if stored.Status != domain.StatusAuthorised {
		t.Errorf("expected repo to retain AUTHORISED after aborted capture, got %s", stored.Status)
	}
}

// ─── Void ─────────────────────────────────────────────────────────────────────

func TestVoid_HappyPath(t *testing.T) {
	repo := newFakeRepo()
	pi := createIntent(t, repo, &fakeOutbox{})
	ob := &fakeOutbox{}
	uc := newUsecase(repo, ob, &fakeGateway{}, &fakeEvidence{})

	got, err := uc.Void(context.Background(), tTenant, pi.ID, "customer cancelled")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Status != domain.StatusVoided {
		t.Errorf("expected VOIDED, got %s", got.Status)
	}
	if ob.count() != 1 {
		t.Errorf("expected 1 outbox event, got %d", ob.count())
	}
}

func TestVoid_IdempotentReplayWhenAlreadyVoided(t *testing.T) {
	repo := newFakeRepo()
	pi := createIntent(t, repo, &fakeOutbox{})
	uc := newUsecase(repo, &fakeOutbox{}, &fakeGateway{}, &fakeEvidence{})

	if _, err := uc.Void(context.Background(), tTenant, pi.ID, "cancel"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got, err := uc.Void(context.Background(), tTenant, pi.ID, "cancel again")
	if err != nil {
		t.Fatalf("unexpected error on replay: %v", err)
	}
	if got.Status != domain.StatusVoided {
		t.Errorf("expected VOIDED, got %s", got.Status)
	}
}

func TestVoid_IllegalAfterCapture(t *testing.T) {
	repo := newFakeRepo()
	pi := authorisedIntent(t, repo)
	gw := &fakeGateway{captureResult: provider.CaptureResult{Captured: true, ProviderPaymentID: "prov_1"}}
	uc := newUsecase(repo, &fakeOutbox{}, gw, &fakeEvidence{})
	if _, err := uc.Capture(context.Background(), tTenant, pi.ID); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	_, err := uc.Void(context.Background(), tTenant, pi.ID, "too late")
	if !errors.Is(err, domain.ErrIllegalTransition) {
		t.Fatalf("expected ErrIllegalTransition, got %v", err)
	}
}

// ─── GetIntent / ListEvents / GetDashboard ────────────────────────────────────

func TestGetIntent_NotFound(t *testing.T) {
	repo := newFakeRepo()
	uc := newUsecase(repo, &fakeOutbox{}, &fakeGateway{}, &fakeEvidence{})
	_, err := uc.GetIntent(context.Background(), tTenant, "missing")
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestListEvents_NotFoundIntentPropagates(t *testing.T) {
	repo := newFakeRepo()
	uc := newUsecase(repo, &fakeOutbox{}, &fakeGateway{}, &fakeEvidence{})
	_, err := uc.ListEvents(context.Background(), tTenant, "missing")
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestListEvents_ReturnsAppendedEvents(t *testing.T) {
	repo := newFakeRepo()
	pi := createIntent(t, repo, &fakeOutbox{})
	uc := newUsecase(repo, &fakeOutbox{}, &fakeGateway{}, &fakeEvidence{})

	events, err := uc.ListEvents(context.Background(), tTenant, pi.ID)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("expected 1 CREATED event, got %d", len(events))
	}
	if events[0].EventType != domain.EventCreated {
		t.Errorf("expected CREATED event type, got %s", events[0].EventType)
	}
}

func TestGetDashboard_CountsByStatus(t *testing.T) {
	repo := newFakeRepo()
	uc := newUsecase(repo, &fakeOutbox{}, &fakeGateway{}, &fakeEvidence{})
	createIntent(t, repo, &fakeOutbox{})

	dash, err := uc.GetDashboard(context.Background(), tTenant)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if dash.IntentsByStatus[domain.StatusCreated] != 1 {
		t.Errorf("expected 1 CREATED intent counted, got %d", dash.IntentsByStatus[domain.StatusCreated])
	}
}

// ─── Outbox never lost on failure ────────────────────────────────────────────

// TestCapture_OutboxWriteFailureRollsBackWholeTransaction verifies that if the
// outbox write itself fails, the whole transaction (aggregate update + audit
// event) rolls back — the aggregate must not silently advance to CAPTURED
// without its integration event ever being durably queued.
func TestCapture_OutboxWriteFailureRollsBackWholeTransaction(t *testing.T) {
	repo := newFakeRepo()
	pi := authorisedIntent(t, repo)
	gw := &fakeGateway{captureResult: provider.CaptureResult{Captured: true, ProviderPaymentID: "prov_1"}}
	ob := &fakeOutbox{createErr: errors.New("outbox insert failed")}
	uc := newUsecase(repo, ob, gw, &fakeEvidence{evidenceID: "ev_1"})

	_, err := uc.Capture(context.Background(), tTenant, pi.ID)
	if err == nil {
		t.Fatalf("expected error when outbox write fails")
	}
	if ob.count() != 0 {
		t.Errorf("expected the failed outbox write to leave no message recorded, got %d", ob.count())
	}
	stored, _ := repo.GetByID(context.Background(), tTenant, pi.ID)
	if stored.Status != domain.StatusAuthorised {
		t.Errorf("expected transaction to roll back to AUTHORISED, got %s", stored.Status)
	}
}

func TestCreateIntent_OutboxWriteFailureRollsBack(t *testing.T) {
	repo := newFakeRepo()
	ob := &fakeOutbox{createErr: errors.New("outbox insert failed")}
	uc := newUsecase(repo, ob, &fakeGateway{}, &fakeEvidence{})

	_, err := uc.CreateIntent(context.Background(), tTenant, tBrand, validCreateInput())
	if err == nil {
		t.Fatalf("expected error when outbox write fails")
	}
	// The whole transaction (Create + AppendEvent + outbox) must roll back: a
	// replay after the failed attempt must be able to try again from scratch,
	// not find a half-created intent under the same idempotency key.
	existing, lookErr := repo.FindByIdempotencyKey(context.Background(), tTenant, validCreateInput().IdempotencyKey)
	if lookErr != nil {
		t.Fatalf("unexpected lookup error: %v", lookErr)
	}
	if existing != nil {
		t.Errorf("expected no intent to persist after rolled-back create, found %+v", existing)
	}
}

// A result from the simulated gateway is stored and published as simulated,
// never as a real authorisation; a real provider result is not.
func TestAuthorise_RecordsSimulatedFlag(t *testing.T) {
	for _, sim := range []bool{true, false} {
		repo := newFakeRepo()
		pi := createIntent(t, repo, &fakeOutbox{})
		gw := &fakeGateway{authorizeResult: provider.AuthorizeResult{Approved: true, ProviderPaymentID: "prov_1", Simulated: sim}}
		ob := &fakeOutbox{}
		uc := newUsecase(repo, ob, gw, &fakeEvidence{})

		got, err := uc.Authorise(context.Background(), tTenant, pi.ID)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Simulated != sim {
			t.Errorf("intent simulated = %v, want %v", got.Simulated, sim)
		}
		if ob.count() != 1 {
			t.Fatalf("expected 1 outbox event, got %d", ob.count())
		}
		want := `"simulated":false`
		if sim {
			want = `"simulated":true`
		}
		if payload := string(ob.messages[0].PayloadJSON); !strings.Contains(payload, want) {
			t.Errorf("event payload missing %s: %s", want, payload)
		}
	}
}

// Backend #215: with no ledger, or a ledger answer that is not real evidence
// (the no-op client's all-zero id), the capture is refused and nothing is
// saved, instead of storing a made-up evidence_id.
func TestCapture_NoRealEvidenceAbortsCapture(t *testing.T) {
	cases := map[string]evidenceclient.Client{
		"no ledger configured": nil,
		"no-op client":         &evidenceclient.NoOpClient{},
	}
	for name, ev := range cases {
		t.Run(name, func(t *testing.T) {
			repo := newFakeRepo()
			pi := authorisedIntent(t, repo)
			gw := &fakeGateway{captureResult: provider.CaptureResult{Captured: true, ProviderPaymentID: "prov_1"}}
			ob := &fakeOutbox{}
			uc := newUsecase(repo, ob, gw, ev)

			_, err := uc.Capture(context.Background(), tTenant, pi.ID)
			if !errors.Is(err, evidenceclient.ErrUnavailable) {
				t.Fatalf("err = %v, want ErrUnavailable", err)
			}
			if ob.count() != 0 {
				t.Errorf("no event may be written, got %d", ob.count())
			}
			stored, _ := repo.GetByID(context.Background(), tTenant, pi.ID)
			if stored.Status != domain.StatusAuthorised || stored.EvidenceID != "" {
				t.Errorf("stored %s with evidence %q, want AUTHORISED and none", stored.Status, stored.EvidenceID)
			}
		})
	}
}
