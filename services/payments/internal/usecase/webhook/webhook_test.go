package webhook

import (
	"context"
	"errors"
	"strings"
	"testing"

	paymentDomain "zoikonex/payments/internal/domain/payment"
)

const tTenant = "tn_1"

func newUsecase(repo *fakePaymentRepo, ob *fakeOutbox, ev *fakeEvidence) *webhookUsecase {
	return &webhookUsecase{
		paymentRepo: repo,
		outbox:      ob,
		txManager:   &fakeTxManager{},
		evidence:    ev,
	}
}

func createdIntent() *paymentDomain.PaymentIntent {
	return &paymentDomain.PaymentIntent{
		ID:                  "pi_1",
		TenantID:            tTenant,
		AccountID:           "acc_1",
		CustomerID:          "cust_1",
		DataResidencyRegion: "us-east-1",
		Status:              paymentDomain.StatusCreated,
		AmountMinorUnits:    1000,
		CurrencyCode:        "USD",
		ProviderName:        "MTN_MOMO",
		ProviderPaymentID:   "prov_pay_1",
		Version:             1,
	}
}

func authorisedIntent() *paymentDomain.PaymentIntent {
	pi := createdIntent()
	pi.Status = paymentDomain.StatusAuthorised
	return pi
}

// ─── Idempotency / replay dedup ───────────────────────────────────────────────

func TestProcess_DuplicateProviderEventIsNoOp(t *testing.T) {
	repo := newFakePaymentRepo()
	repo.put(createdIntent())
	repo.markEventSeen("evt_dup_1")
	ob := &fakeOutbox{}
	uc := newUsecase(repo, ob, &fakeEvidence{})

	res, err := uc.Process(context.Background(), tTenant, Input{
		ProviderName:      "MTN_MOMO",
		ProviderEventID:   "evt_dup_1",
		Kind:              KindAuthorised,
		ProviderPaymentID: "prov_pay_1",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.Duplicate {
		t.Errorf("expected Duplicate=true for a previously seen provider event")
	}
	if res.Applied != "none" {
		t.Errorf("expected Applied=none, got %s", res.Applied)
	}
	if repo.updateCalls != 0 {
		t.Errorf("expected no Update call for a duplicate webhook, got %d", repo.updateCalls)
	}
	if ob.count() != 0 {
		t.Errorf("expected no outbox event for a duplicate webhook, got %d", ob.count())
	}
}

func TestProcess_SameEventTwiceOnlyAppliesOnce(t *testing.T) {
	// End-to-end replay test: process the same webhook payload twice through
	// the real dedup path (ProviderEventSeen becomes true after AppendEvent).
	repo := newFakePaymentRepo()
	repo.put(createdIntent())
	ob := &fakeOutbox{}
	uc := newUsecase(repo, ob, &fakeEvidence{})

	in := Input{
		ProviderName:      "MTN_MOMO",
		ProviderEventID:   "evt_1",
		Kind:              KindAuthorised,
		ProviderPaymentID: "prov_pay_1",
	}

	first, err := uc.Process(context.Background(), tTenant, in)
	if err != nil {
		t.Fatalf("unexpected error on first process: %v", err)
	}
	if first.Duplicate {
		t.Fatalf("expected first delivery to not be marked duplicate")
	}
	if first.NewStatus != paymentDomain.StatusAuthorised {
		t.Fatalf("expected AUTHORISED after first delivery, got %s", first.NewStatus)
	}

	second, err := uc.Process(context.Background(), tTenant, in)
	if err != nil {
		t.Fatalf("unexpected error on replay: %v", err)
	}
	if !second.Duplicate {
		t.Fatalf("expected replay to be detected as duplicate")
	}
	if repo.updateCalls != 1 {
		t.Errorf("expected exactly 1 Update call across both deliveries (no double-apply), got %d", repo.updateCalls)
	}
	if ob.count() != 1 {
		t.Errorf("expected exactly 1 outbox event across both deliveries, got %d", ob.count())
	}
}

// ─── Not found ────────────────────────────────────────────────────────────────

func TestProcess_UnknownProviderPaymentIDNotFound(t *testing.T) {
	repo := newFakePaymentRepo()
	uc := newUsecase(repo, &fakeOutbox{}, &fakeEvidence{})

	_, err := uc.Process(context.Background(), tTenant, Input{
		ProviderName:      "MTN_MOMO",
		ProviderEventID:   "evt_1",
		Kind:              KindAuthorised,
		ProviderPaymentID: "unknown_ref",
	})
	if !errors.Is(err, paymentDomain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

// ─── KindAuthorised ───────────────────────────────────────────────────────────

func TestProcess_AuthorisedFromCreated(t *testing.T) {
	repo := newFakePaymentRepo()
	repo.put(createdIntent())
	ob := &fakeOutbox{}
	uc := newUsecase(repo, ob, &fakeEvidence{})

	res, err := uc.Process(context.Background(), tTenant, Input{
		ProviderName:      "MTN_MOMO",
		ProviderEventID:   "evt_1",
		Kind:              KindAuthorised,
		ProviderPaymentID: "prov_pay_1",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.NewStatus != paymentDomain.StatusAuthorised {
		t.Errorf("expected AUTHORISED, got %s", res.NewStatus)
	}
	if res.Applied != "authorised" {
		t.Errorf("expected applied=authorised, got %s", res.Applied)
	}
	if len(ob.eventTypes()) != 1 || ob.eventTypes()[0] != paymentDomain.EventAuthorised {
		t.Errorf("expected payment.authorisation.succeeded.v1 event, got %v", ob.eventTypes())
	}
}

func TestProcess_AuthorisedIgnoredWhenNotCreated(t *testing.T) {
	// Webhook arrives for an intent that's already past CREATED (e.g. already
	// AUTHORISED via another path) — must be a no-op, not an illegal-transition
	// crash, and must not re-emit the integration event.
	repo := newFakePaymentRepo()
	repo.put(authorisedIntent())
	ob := &fakeOutbox{}
	uc := newUsecase(repo, ob, &fakeEvidence{})

	res, err := uc.Process(context.Background(), tTenant, Input{
		ProviderName:      "MTN_MOMO",
		ProviderEventID:   "evt_1",
		Kind:              KindAuthorised,
		ProviderPaymentID: "prov_pay_1",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.NewStatus != paymentDomain.StatusAuthorised {
		t.Errorf("expected status to remain AUTHORISED, got %s", res.NewStatus)
	}
	if res.Applied != "recorded" {
		t.Errorf("expected applied=recorded (no-op transition), got %s", res.Applied)
	}
	if ob.count() != 0 {
		t.Errorf("expected no integration event when status didn't change, got %d", ob.count())
	}
}

// ─── KindCaptured ─────────────────────────────────────────────────────────────

func TestProcess_CapturedFromAuthorised(t *testing.T) {
	repo := newFakePaymentRepo()
	repo.put(authorisedIntent())
	ob := &fakeOutbox{}
	ev := &fakeEvidence{evidenceID: "ev_webhook_capture"}
	uc := newUsecase(repo, ob, ev)

	res, err := uc.Process(context.Background(), tTenant, Input{
		ProviderName:      "MTN_MOMO",
		ProviderEventID:   "evt_capture_1",
		Kind:              KindCaptured,
		ProviderPaymentID: "prov_pay_1",
		AmountMinor:       1000,
		CurrencyCode:      "USD",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.NewStatus != paymentDomain.StatusCaptured {
		t.Errorf("expected CAPTURED, got %s", res.NewStatus)
	}
	if ev.appendCalls != 1 {
		t.Errorf("expected evidence append exactly once for webhook capture, got %d", ev.appendCalls)
	}
	pi, _ := repo.GetByID(context.Background(), tTenant, "pi_1")
	if pi.EvidenceID != "ev_webhook_capture" {
		t.Errorf("expected evidence id to be persisted on the intent, got %s", pi.EvidenceID)
	}
}

func TestProcess_CapturedIgnoredWhenNotAuthorised(t *testing.T) {
	repo := newFakePaymentRepo()
	repo.put(createdIntent()) // still CREATED, not AUTHORISED
	ob := &fakeOutbox{}
	ev := &fakeEvidence{}
	uc := newUsecase(repo, ob, ev)

	res, err := uc.Process(context.Background(), tTenant, Input{
		ProviderName:      "MTN_MOMO",
		ProviderEventID:   "evt_capture_1",
		Kind:              KindCaptured,
		ProviderPaymentID: "prov_pay_1",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.NewStatus != paymentDomain.StatusCreated {
		t.Errorf("expected status to remain CREATED, got %s", res.NewStatus)
	}
	if ev.appendCalls != 0 {
		t.Errorf("expected no evidence append when capture webhook is ignored, got %d", ev.appendCalls)
	}
	if ob.count() != 0 {
		t.Errorf("expected no outbox event, got %d", ob.count())
	}
}

func TestProcess_CapturedEvidenceFailureAbortsWholeWebhook(t *testing.T) {
	repo := newFakePaymentRepo()
	repo.put(authorisedIntent())
	ev := &fakeEvidence{appendErr: errors.New("evidence ledger unavailable")}
	uc := newUsecase(repo, &fakeOutbox{}, ev)

	_, err := uc.Process(context.Background(), tTenant, Input{
		ProviderName:      "MTN_MOMO",
		ProviderEventID:   "evt_capture_1",
		Kind:              KindCaptured,
		ProviderPaymentID: "prov_pay_1",
	})
	if err == nil {
		t.Fatalf("expected error when evidence append fails")
	}
	if repo.updateCalls != 0 {
		t.Errorf("expected no Update to be attempted when evidence append fails before the transaction, got %d", repo.updateCalls)
	}
}

// ─── KindFailed ───────────────────────────────────────────────────────────────

func TestProcess_FailedFromCreatedOrAuthorised(t *testing.T) {
	t.Run("from created", func(t *testing.T) {
		repo := newFakePaymentRepo()
		repo.put(createdIntent())
		uc := newUsecase(repo, &fakeOutbox{}, &fakeEvidence{})

		res, err := uc.Process(context.Background(), tTenant, Input{
			ProviderName:      "MTN_MOMO",
			ProviderEventID:   "evt_fail_1",
			Kind:              KindFailed,
			ProviderPaymentID: "prov_pay_1",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.NewStatus != paymentDomain.StatusFailed {
			t.Errorf("expected FAILED, got %s", res.NewStatus)
		}
	})
	t.Run("from authorised", func(t *testing.T) {
		repo := newFakePaymentRepo()
		repo.put(authorisedIntent())
		uc := newUsecase(repo, &fakeOutbox{}, &fakeEvidence{})

		res, err := uc.Process(context.Background(), tTenant, Input{
			ProviderName:      "MTN_MOMO",
			ProviderEventID:   "evt_fail_1",
			Kind:              KindFailed,
			ProviderPaymentID: "prov_pay_1",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.NewStatus != paymentDomain.StatusFailed {
			t.Errorf("expected FAILED, got %s", res.NewStatus)
		}
	})
}

func TestProcess_FailedIgnoredWhenAlreadyTerminal(t *testing.T) {
	repo := newFakePaymentRepo()
	pi := authorisedIntent()
	pi.Status = paymentDomain.StatusCaptured
	repo.put(pi)
	uc := newUsecase(repo, &fakeOutbox{}, &fakeEvidence{})

	res, err := uc.Process(context.Background(), tTenant, Input{
		ProviderName:      "MTN_MOMO",
		ProviderEventID:   "evt_fail_1",
		Kind:              KindFailed,
		ProviderPaymentID: "prov_pay_1",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.NewStatus != paymentDomain.StatusCaptured {
		t.Errorf("expected status to remain CAPTURED (late failure webhook ignored), got %s", res.NewStatus)
	}
}

// ─── KindChargeback ───────────────────────────────────────────────────────────

func TestProcess_ChargebackDoesNotChangeStatusButEmitsEvent(t *testing.T) {
	repo := newFakePaymentRepo()
	pi := authorisedIntent()
	pi.Status = paymentDomain.StatusCaptured
	pi.InvoiceID = "inv_1"
	repo.put(pi)
	ob := &fakeOutbox{}
	uc := newUsecase(repo, ob, &fakeEvidence{})

	res, err := uc.Process(context.Background(), tTenant, Input{
		ProviderName:      "MTN_MOMO",
		ProviderEventID:   "evt_cb_1",
		Kind:              KindChargeback,
		ProviderPaymentID: "prov_pay_1",
		AmountMinor:       1000,
		CurrencyCode:      "USD",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.NewStatus != paymentDomain.StatusCaptured {
		t.Errorf("expected chargeback to leave status unchanged (CAPTURED), got %s", res.NewStatus)
	}
	if res.Applied != "chargeback_recorded" {
		t.Errorf("expected applied=chargeback_recorded, got %s", res.Applied)
	}
	found := false
	for _, et := range ob.eventTypes() {
		if et == paymentDomain.EventChargebackRecorded {
			found = true
		}
	}
	if !found {
		t.Errorf("expected chargeback.recorded integration event to be emitted, got %v", ob.eventTypes())
	}
	// Billing finds the bill by this field, and needs it present even when empty.
	if payload := string(ob.messages[len(ob.messages)-1].PayloadJSON); !strings.Contains(payload, `"invoice_id":"inv_1"`) {
		t.Errorf("the event does not name the bill: %s", payload)
	}
	// Chargeback must still be recorded in the payment_events audit log even
	// though no state changed — this is the CHARGEBACK event row itself.
	events, _ := repo.ListEvents(context.Background(), tTenant, "pi_1")
	hasChargebackEvent := false
	for _, ev := range events {
		if ev.EventType == paymentDomain.EventChargeback {
			hasChargebackEvent = true
		}
	}
	if !hasChargebackEvent {
		t.Errorf("expected a CHARGEBACK audit event to be appended")
	}
}

func TestProcess_ChargebackDuplicateEventIDIsDeduped(t *testing.T) {
	repo := newFakePaymentRepo()
	pi := authorisedIntent()
	pi.Status = paymentDomain.StatusCaptured
	repo.put(pi)
	ob := &fakeOutbox{}
	uc := newUsecase(repo, ob, &fakeEvidence{})

	in := Input{
		ProviderName:      "MTN_MOMO",
		ProviderEventID:   "evt_cb_dup",
		Kind:              KindChargeback,
		ProviderPaymentID: "prov_pay_1",
	}
	if _, err := uc.Process(context.Background(), tTenant, in); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	res, err := uc.Process(context.Background(), tTenant, in)
	if err != nil {
		t.Fatalf("unexpected error on replay: %v", err)
	}
	if !res.Duplicate {
		t.Errorf("expected replayed chargeback webhook to be flagged duplicate")
	}
	// Only 1 chargeback integration event should have been emitted, not 2.
	count := 0
	for _, et := range ob.eventTypes() {
		if et == paymentDomain.EventChargebackRecorded {
			count++
		}
	}
	if count != 1 {
		t.Errorf("expected exactly 1 chargeback.recorded event, got %d", count)
	}
}

// ─── Unknown kind ─────────────────────────────────────────────────────────────

func TestProcess_UnknownKindRecordsWebhookButNoTransition(t *testing.T) {
	repo := newFakePaymentRepo()
	repo.put(createdIntent())
	ob := &fakeOutbox{}
	uc := newUsecase(repo, ob, &fakeEvidence{})

	res, err := uc.Process(context.Background(), tTenant, Input{
		ProviderName:      "MTN_MOMO",
		ProviderEventID:   "evt_unknown_1",
		Kind:              "SOME_UNRECOGNISED_KIND",
		ProviderPaymentID: "prov_pay_1",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.NewStatus != paymentDomain.StatusCreated {
		t.Errorf("expected status unchanged for unknown kind, got %s", res.NewStatus)
	}
	if ob.count() != 0 {
		t.Errorf("expected no outbox event for unknown kind, got %d", ob.count())
	}
}

// ─── Outbox failure ───────────────────────────────────────────────────────────

func TestProcess_OutboxWriteFailurePropagatesError(t *testing.T) {
	repo := newFakePaymentRepo()
	repo.put(createdIntent())
	ob := &fakeOutbox{createErr: errors.New("outbox insert failed")}
	uc := newUsecase(repo, ob, &fakeEvidence{})

	_, err := uc.Process(context.Background(), tTenant, Input{
		ProviderName:      "MTN_MOMO",
		ProviderEventID:   "evt_1",
		Kind:              KindAuthorised,
		ProviderPaymentID: "prov_pay_1",
	})
	if err == nil {
		t.Fatalf("expected error when outbox write fails")
	}
}
