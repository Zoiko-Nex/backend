package refund

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	paymentDomain "zoikonex/payments/internal/domain/payment"
	"zoikonex/payments/internal/domain/provider"
	domain "zoikonex/payments/internal/domain/refund"
	provideradapter "zoikonex/payments/internal/repository/provider"
)

const tTenant = "tn_1"

func newUsecase(refundRepo *fakeRefundRepo, paymentRepo *fakePaymentRepo, ob *fakeOutbox, gw *fakeGateway, ev *fakeEvidence) *refundUsecase {
	return &refundUsecase{
		refundRepo:  refundRepo,
		paymentRepo: paymentRepo,
		outbox:      ob,
		gateway:     gw,
		txManager:   &fakeTxManager{},
		evidence:    ev,
	}
}

func capturedIntent(amountMinor int64) *paymentDomain.PaymentIntent {
	return &paymentDomain.PaymentIntent{
		ID:                  "pi_1",
		TenantID:            tTenant,
		AccountID:           "acc_1",
		CustomerID:          "cust_1",
		DataResidencyRegion: "us-east-1",
		Status:              paymentDomain.StatusCaptured,
		AmountMinorUnits:    amountMinor,
		CurrencyCode:        "USD",
		ProviderName:        "STRIPE",
		ProviderPaymentID:   "prov_pay_1",
		Version:             3,
	}
}

func validRefundInput() CreateInput {
	return CreateInput{
		PaymentIntentID:   "pi_1",
		RefundAmountMinor: 400,
		CurrencyCode:      "USD",
		ReasonCode:        "CUSTOMER_REQUEST",
		IdempotencyKey:    "ridem_1",
	}
}

// ─── Happy paths ──────────────────────────────────────────────────────────────

func TestCreateRefund_PartialRefund_HappyPath(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000))
	refundRepo := newFakeRefundRepo()
	gw := &fakeGateway{refundResult: provider.RefundResult{Accepted: true, ProviderRefundID: "prov_rf_1"}}
	ob := &fakeOutbox{}
	uc := newUsecase(refundRepo, paymentRepo, ob, gw, &fakeEvidence{})

	rf, err := uc.CreateRefund(context.Background(), tTenant, validRefundInput())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rf.Status != domain.StatusCompleted {
		t.Errorf("expected COMPLETED, got %s", rf.Status)
	}
	if rf.RefundAmountMinor != 400 {
		t.Errorf("expected refund amount 400, got %d", rf.RefundAmountMinor)
	}
	// Partial refund must NOT flip the original intent to REFUNDED.
	pi, _ := paymentRepo.GetByID(context.Background(), tTenant, "pi_1")
	if pi.Status != paymentDomain.StatusCaptured {
		t.Errorf("expected original intent to remain CAPTURED after partial refund, got %s", pi.Status)
	}
	if ob.count() != 1 {
		t.Errorf("expected 1 outbox event, got %d", ob.count())
	}
}

func TestCreateRefund_FullRefund_FlipsIntentToRefunded(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000))
	refundRepo := newFakeRefundRepo()
	gw := &fakeGateway{refundResult: provider.RefundResult{Accepted: true, ProviderRefundID: "prov_rf_1"}}
	uc := newUsecase(refundRepo, paymentRepo, &fakeOutbox{}, gw, &fakeEvidence{})

	in := validRefundInput()
	in.RefundAmountMinor = 1000
	rf, err := uc.CreateRefund(context.Background(), tTenant, in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rf.Status != domain.StatusCompleted {
		t.Errorf("expected COMPLETED, got %s", rf.Status)
	}
	pi, _ := paymentRepo.GetByID(context.Background(), tTenant, "pi_1")
	if pi.Status != paymentDomain.StatusRefunded {
		t.Errorf("expected original intent to flip to REFUNDED, got %s", pi.Status)
	}
}

func TestCreateRefund_FromSettledIntentAllowed(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	pi := capturedIntent(1000)
	pi.Status = paymentDomain.StatusSettled
	paymentRepo.put(pi)
	refundRepo := newFakeRefundRepo()
	gw := &fakeGateway{refundResult: provider.RefundResult{Accepted: true, ProviderRefundID: "prov_rf_1"}}
	uc := newUsecase(refundRepo, paymentRepo, &fakeOutbox{}, gw, &fakeEvidence{})

	_, err := uc.CreateRefund(context.Background(), tTenant, validRefundInput())
	if err != nil {
		t.Fatalf("unexpected error refunding a SETTLED intent: %v", err)
	}
}

// ─── Idempotency: replay must not double-refund ──────────────────────────────

func TestCreateRefund_IdempotentReplay(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000))
	refundRepo := newFakeRefundRepo()
	gw := &fakeGateway{refundResult: provider.RefundResult{Accepted: true, ProviderRefundID: "prov_rf_1"}}
	ob := &fakeOutbox{}
	uc := newUsecase(refundRepo, paymentRepo, ob, gw, &fakeEvidence{})

	in := validRefundInput()
	first, err := uc.CreateRefund(context.Background(), tTenant, in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	second, err := uc.CreateRefund(context.Background(), tTenant, in)
	if err != nil {
		t.Fatalf("unexpected error on replay: %v", err)
	}
	if first.ID != second.ID {
		t.Errorf("expected replay to return the same refund id")
	}
	if refundRepo.createCalls != 1 {
		t.Errorf("expected exactly 1 refund Create call (no double refund), got %d", refundRepo.createCalls)
	}
	if gw.refundCalls != 1 {
		t.Errorf("expected exactly 1 gateway refund call, got %d", gw.refundCalls)
	}
	if ob.count() != 1 {
		t.Errorf("expected exactly 1 outbox event, got %d", ob.count())
	}
}

func TestCreateRefund_MissingIdempotencyKey(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000))
	uc := newUsecase(newFakeRefundRepo(), paymentRepo, &fakeOutbox{}, &fakeGateway{}, &fakeEvidence{})

	in := validRefundInput()
	in.IdempotencyKey = ""
	_, err := uc.CreateRefund(context.Background(), tTenant, in)
	if !errors.Is(err, domain.ErrMissingIdempotacy) {
		t.Fatalf("expected ErrMissingIdempotacy, got %v", err)
	}
}

// ─── Refund exceeding original payment amount ────────────────────────────────

func TestCreateRefund_ExceedsCapturedAmount(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000))
	refundRepo := newFakeRefundRepo()
	uc := newUsecase(refundRepo, paymentRepo, &fakeOutbox{}, &fakeGateway{}, &fakeEvidence{})

	in := validRefundInput()
	in.RefundAmountMinor = 1500
	_, err := uc.CreateRefund(context.Background(), tTenant, in)
	if !errors.Is(err, paymentDomain.ErrAmountExceeds) {
		t.Fatalf("expected ErrAmountExceeds, got %v", err)
	}
	if refundRepo.createCalls != 0 {
		t.Errorf("expected no refund to be created when amount exceeds captured, got %d", refundRepo.createCalls)
	}
}

func TestCreateRefund_SecondRefundExceedsRemainingAmount(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000))
	refundRepo := newFakeRefundRepo()
	gw := &fakeGateway{refundResult: provider.RefundResult{Accepted: true, ProviderRefundID: "prov_rf_1"}}
	uc := newUsecase(refundRepo, paymentRepo, &fakeOutbox{}, gw, &fakeEvidence{})

	// First refund takes 700 of 1000.
	in1 := validRefundInput()
	in1.RefundAmountMinor = 700
	if _, err := uc.CreateRefund(context.Background(), tTenant, in1); err != nil {
		t.Fatalf("unexpected error on first refund: %v", err)
	}

	// Second refund requests 400 more (700+400=1100 > 1000) — must be rejected.
	in2 := validRefundInput()
	in2.IdempotencyKey = "ridem_2"
	in2.RefundAmountMinor = 400
	_, err := uc.CreateRefund(context.Background(), tTenant, in2)
	if !errors.Is(err, paymentDomain.ErrAmountExceeds) {
		t.Fatalf("expected ErrAmountExceeds on cumulative over-refund, got %v", err)
	}
}

// TestCreateRefund_DoubleRefundPrevention verifies that after a full refund
// completes and the intent flips to REFUNDED, any further refund attempt
// against the same intent is rejected (not doubly refunded) because the
// intent is no longer CAPTURED/SETTLED and/or the remaining refundable amount
// is zero.
func TestCreateRefund_DoubleRefundPrevention(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000))
	refundRepo := newFakeRefundRepo()
	gw := &fakeGateway{refundResult: provider.RefundResult{Accepted: true, ProviderRefundID: "prov_rf_1"}}
	uc := newUsecase(refundRepo, paymentRepo, &fakeOutbox{}, gw, &fakeEvidence{})

	in1 := validRefundInput()
	in1.RefundAmountMinor = 1000
	if _, err := uc.CreateRefund(context.Background(), tTenant, in1); err != nil {
		t.Fatalf("unexpected error on full refund: %v", err)
	}

	in2 := validRefundInput()
	in2.IdempotencyKey = "ridem_2"
	in2.RefundAmountMinor = 1
	_, err := uc.CreateRefund(context.Background(), tTenant, in2)
	if err == nil {
		t.Fatalf("expected error attempting to refund an already fully-refunded intent")
	}
	// Must be rejected either because the intent transitioned out of
	// CAPTURED/SETTLED, or because the cumulative amount exceeds the captured
	// total (the usecase currently enforces the former first).
	if !errors.Is(err, paymentDomain.ErrIllegalTransition) && !errors.Is(err, paymentDomain.ErrAmountExceeds) {
		t.Fatalf("expected ErrIllegalTransition or ErrAmountExceeds, got %v", err)
	}
}

// ─── Currency mismatch ────────────────────────────────────────────────────────

func TestCreateRefund_CurrencyMismatch(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000))
	uc := newUsecase(newFakeRefundRepo(), paymentRepo, &fakeOutbox{}, &fakeGateway{}, &fakeEvidence{})

	in := validRefundInput()
	in.CurrencyCode = "EUR"
	_, err := uc.CreateRefund(context.Background(), tTenant, in)
	if !errors.Is(err, paymentDomain.ErrCurrencyMismatch) {
		t.Fatalf("expected ErrCurrencyMismatch, got %v", err)
	}
}

func TestCreateRefund_EmptyCurrencyDefaultsToIntentCurrency(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000))
	gw := &fakeGateway{refundResult: provider.RefundResult{Accepted: true}}
	uc := newUsecase(newFakeRefundRepo(), paymentRepo, &fakeOutbox{}, gw, &fakeEvidence{})

	in := validRefundInput()
	in.CurrencyCode = ""
	rf, err := uc.CreateRefund(context.Background(), tTenant, in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rf.CurrencyCode != "USD" {
		t.Errorf("expected refund currency to default to intent currency USD, got %s", rf.CurrencyCode)
	}
}

// ─── Illegal state / not found ────────────────────────────────────────────────

func TestCreateRefund_IntentNotFound(t *testing.T) {
	uc := newUsecase(newFakeRefundRepo(), newFakePaymentRepo(), &fakeOutbox{}, &fakeGateway{}, &fakeEvidence{})
	_, err := uc.CreateRefund(context.Background(), tTenant, validRefundInput())
	if !errors.Is(err, paymentDomain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestCreateRefund_IntentNotYetCaptured(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	pi := capturedIntent(1000)
	pi.Status = paymentDomain.StatusAuthorised
	paymentRepo.put(pi)
	uc := newUsecase(newFakeRefundRepo(), paymentRepo, &fakeOutbox{}, &fakeGateway{}, &fakeEvidence{})

	_, err := uc.CreateRefund(context.Background(), tTenant, validRefundInput())
	if !errors.Is(err, paymentDomain.ErrIllegalTransition) {
		t.Fatalf("expected ErrIllegalTransition, got %v", err)
	}
}

func TestCreateRefund_ZeroAmountRejectedByDomainValidation(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000))
	uc := newUsecase(newFakeRefundRepo(), paymentRepo, &fakeOutbox{}, &fakeGateway{}, &fakeEvidence{})

	in := validRefundInput()
	in.RefundAmountMinor = 0
	_, err := uc.CreateRefund(context.Background(), tTenant, in)
	if !errors.Is(err, domain.ErrNonPositiveAmount) {
		t.Fatalf("expected ErrNonPositiveAmount, got %v", err)
	}
}

// ─── Provider outcomes ────────────────────────────────────────────────────────

func TestCreateRefund_ProviderPendingLeavesRefundProcessing(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000))
	gw := &fakeGateway{refundResult: provider.RefundResult{Pending: true, ProviderRefundID: "prov_rf_pending"}}
	ob := &fakeOutbox{}
	uc := newUsecase(newFakeRefundRepo(), paymentRepo, ob, gw, &fakeEvidence{})

	rf, err := uc.CreateRefund(context.Background(), tTenant, validRefundInput())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rf.Status != domain.StatusProcessing {
		t.Errorf("expected PROCESSING, got %s", rf.Status)
	}
	// A processing (not yet completed) refund still emits its integration event
	// per the usecase's emit condition (Completed || Processing).
	if ob.count() != 1 {
		t.Errorf("expected 1 outbox event for processing refund, got %d", ob.count())
	}
	// Intent must not flip to REFUNDED while the refund is still pending.
	pi, _ := paymentRepo.GetByID(context.Background(), tTenant, "pi_1")
	if pi.Status != paymentDomain.StatusCaptured {
		t.Errorf("expected intent to remain CAPTURED while refund pending, got %s", pi.Status)
	}
}

func TestCreateRefund_ProviderRejectsRefundMarksFailed(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000))
	gw := &fakeGateway{refundResult: provider.RefundResult{Accepted: false, Pending: false, FailureReason: "provider_declined"}}
	ob := &fakeOutbox{}
	uc := newUsecase(newFakeRefundRepo(), paymentRepo, ob, gw, &fakeEvidence{})

	rf, err := uc.CreateRefund(context.Background(), tTenant, validRefundInput())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rf.Status != domain.StatusFailed {
		t.Errorf("expected FAILED, got %s", rf.Status)
	}
	// A failed refund must NOT emit the refund.completed integration event.
	if ob.count() != 0 {
		t.Errorf("expected no outbox event for a failed refund, got %d", ob.count())
	}
	pi, _ := paymentRepo.GetByID(context.Background(), tTenant, "pi_1")
	if pi.Status != paymentDomain.StatusCaptured {
		t.Errorf("expected intent to remain CAPTURED after failed refund, got %s", pi.Status)
	}
}

func TestCreateRefund_GatewayErrorWrapsProviderUnavailable(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000))
	gw := &fakeGateway{refundErr: errors.New("network timeout")}
	uc := newUsecase(newFakeRefundRepo(), paymentRepo, &fakeOutbox{}, gw, &fakeEvidence{})

	_, err := uc.CreateRefund(context.Background(), tTenant, validRefundInput())
	if !errors.Is(err, provider.ErrProviderUnavailable) {
		t.Fatalf("expected ErrProviderUnavailable, got %v", err)
	}
}

// With no real gateway configured, a refund is refused before anything is
// written, exactly as before reservations existed: no refund record, no event,
// and a retry with the same key refunds once a gateway is configured.
func TestCreateRefund_GatewayNotConfiguredRefusesWithoutRecord(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000))
	gw := &fakeGateway{unconfigured: true, refundErr: provider.ErrGatewayNotConfigured}
	refundRepo := newFakeRefundRepo()
	ob := &fakeOutbox{}
	uc := newUsecase(refundRepo, paymentRepo, ob, gw, &fakeEvidence{})

	in := validRefundInput()
	_, err := uc.CreateRefund(context.Background(), tTenant, in)
	if !errors.Is(err, provider.ErrGatewayNotConfigured) {
		t.Fatalf("expected ErrGatewayNotConfigured, got %v", err)
	}
	if existing, _ := refundRepo.FindByIdempotencyKey(context.Background(), tTenant, in.IdempotencyKey); existing != nil {
		t.Errorf("expected no refund record, found %+v", existing)
	}
	if refundRepo.createCalls != 0 || len(gw.requests()) != 0 {
		t.Errorf("expected nothing written or sent, got %d records and %d calls", refundRepo.createCalls, len(gw.requests()))
	}
	if len(ob.messages) != 0 {
		t.Errorf("expected no outbox event, got %d", len(ob.messages))
	}

	// Validation still comes first, as it did before.
	over := validRefundInput()
	over.IdempotencyKey, over.RefundAmountMinor = "ridem_over", 5000
	if _, err := uc.CreateRefund(context.Background(), tTenant, over); !errors.Is(err, paymentDomain.ErrAmountExceeds) {
		t.Errorf("expected ErrAmountExceeds before the gateway check, got %v", err)
	}

	gw.setConfigured(true)
	gw.set(provider.RefundResult{Accepted: true, ProviderRefundID: "prov_rf_1"}, nil)
	rf, err := uc.CreateRefund(context.Background(), tTenant, in)
	if err != nil || rf.Status != domain.StatusCompleted {
		t.Fatalf("a retry with the same key should refund once configured, got %+v, %v", rf, err)
	}
}

// A provider removed after a refund was reserved: an earlier attempt may have
// reached it, so the reservation is not marked failed. It stays PENDING with
// its amount reserved and resumes under the same refund id and key.
func TestCreateRefund_ProviderRemovedAfterReservationStaysPending(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000))
	gw := &fakeGateway{refundErr: errors.New("network timeout")}
	refundRepo := newFakeRefundRepo()
	uc := newUsecase(refundRepo, paymentRepo, &fakeOutbox{}, gw, &fakeEvidence{})

	if _, err := uc.CreateRefund(context.Background(), tTenant, validRefundInput()); !errors.Is(err, provider.ErrProviderUnavailable) {
		t.Fatalf("expected ErrProviderUnavailable, got %v", err)
	}
	gw.set(provider.RefundResult{}, provider.ErrGatewayNotConfigured)
	if _, err := uc.CreateRefund(context.Background(), tTenant, validRefundInput()); !errors.Is(err, provider.ErrGatewayNotConfigured) {
		t.Fatalf("expected ErrGatewayNotConfigured, got %v", err)
	}
	pending, _ := refundRepo.FindByIdempotencyKey(context.Background(), tTenant, "ridem_1")
	if pending == nil || pending.Status != domain.StatusPending {
		t.Fatalf("the reservation must stay PENDING, got %+v", pending)
	}

	gw.set(provider.RefundResult{Accepted: true, ProviderRefundID: "prov_rf_1"}, nil)
	rf, err := uc.CreateRefund(context.Background(), tTenant, validRefundInput())
	if err != nil || rf.ID != pending.ID || rf.Status != domain.StatusCompleted {
		t.Fatalf("expected %s to complete, got %+v, %v", pending.ID, rf, err)
	}
	assertOneProviderRefund(t, gw, pending.ID, "ridem_1")
}

// If evidence cannot be written after the provider accepted, the refund is not
// completed: the reservation stays PENDING, and a retry with the same key
// completes it under the same provider refund and idempotency key.
func TestCreateRefund_EvidenceAppendFailureLeavesReservationForRetry(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000))
	gw := &fakeGateway{refundResult: provider.RefundResult{Accepted: true, ProviderRefundID: "prov_rf_1"}}
	ev := &fakeEvidence{appendErr: errors.New("evidence ledger unavailable")}
	refundRepo := newFakeRefundRepo()
	ob := &fakeOutbox{}
	uc := newUsecase(refundRepo, paymentRepo, ob, gw, ev)

	_, err := uc.CreateRefund(context.Background(), tTenant, validRefundInput())
	if err == nil {
		t.Fatalf("expected error when evidence append fails")
	}
	pending, _ := refundRepo.FindByIdempotencyKey(context.Background(), tTenant, "ridem_1")
	if pending == nil || pending.Status != domain.StatusPending {
		t.Fatalf("expected the reservation to stay PENDING, got %+v", pending)
	}
	if ob.count() != 0 {
		t.Errorf("expected no outbox event before completion, got %d", ob.count())
	}

	ev.appendErr = nil
	rf, err := uc.CreateRefund(context.Background(), tTenant, validRefundInput())
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if rf.ID != pending.ID || rf.Status != domain.StatusCompleted {
		t.Errorf("retry should complete the reservation %s, got %s %s", pending.ID, rf.ID, rf.Status)
	}
	if refundRepo.createCalls != 1 {
		t.Errorf("expected one refund record, got %d", refundRepo.createCalls)
	}
	assertOneProviderRefund(t, gw, pending.ID, "ridem_1")
}

// A provider error may hide a refund the provider made. The reservation stays
// PENDING, keeps its amount reserved against further refunds, and a retry with
// the same key resumes it instead of creating a second refund.
func TestCreateRefund_ProviderErrorKeepsReservationAndRetryResumesIt(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000))
	gw := &fakeGateway{refundErr: errors.New("network timeout")}
	refundRepo := newFakeRefundRepo()
	ob := &fakeOutbox{}
	uc := newUsecase(refundRepo, paymentRepo, ob, gw, &fakeEvidence{})

	if _, err := uc.CreateRefund(context.Background(), tTenant, validRefundInput()); !errors.Is(err, provider.ErrProviderUnavailable) {
		t.Fatalf("expected ErrProviderUnavailable, got %v", err)
	}
	pending, _ := refundRepo.FindByIdempotencyKey(context.Background(), tTenant, "ridem_1")
	if pending == nil || pending.Status != domain.StatusPending {
		t.Fatalf("expected the reservation to stay PENDING, got %+v", pending)
	}

	// 400 is reserved: another 700 would over-refund the 1000 captured.
	other := validRefundInput()
	other.IdempotencyKey, other.RefundAmountMinor = "ridem_other", 700
	if _, err := uc.CreateRefund(context.Background(), tTenant, other); !errors.Is(err, paymentDomain.ErrAmountExceeds) {
		t.Fatalf("expected ErrAmountExceeds while 400 is reserved, got %v", err)
	}

	gw.set(provider.RefundResult{Accepted: true, ProviderRefundID: "prov_rf_1"}, nil)
	rf, err := uc.CreateRefund(context.Background(), tTenant, validRefundInput())
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if rf.ID != pending.ID || rf.Status != domain.StatusCompleted {
		t.Errorf("retry should complete the reservation %s, got %s %s", pending.ID, rf.ID, rf.Status)
	}
	if refundRepo.createCalls != 1 {
		t.Errorf("expected one refund record, got %d", refundRepo.createCalls)
	}
	if ob.count() != 1 {
		t.Errorf("expected one refund.completed event, got %d", ob.count())
	}
	assertOneProviderRefund(t, gw, pending.ID, "ridem_1")

	// A further replay sends nothing.
	before := len(gw.requests())
	if again, err := uc.CreateRefund(context.Background(), tTenant, validRefundInput()); err != nil || again.ID != pending.ID {
		t.Fatalf("replay: %v %v", again, err)
	}
	if len(gw.requests()) != before {
		t.Errorf("a replay of a completed refund must not call the provider")
	}
}

// Concurrent refunds with different keys never reserve more than was captured.
func TestCreateRefund_ConcurrentRefundsCannotOverRefund(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000))
	gw := &fakeGateway{refundResult: provider.RefundResult{Accepted: true, ProviderRefundID: "prov_rf"}}
	refundRepo := newFakeRefundRepo()
	uc := newUsecase(refundRepo, paymentRepo, &fakeOutbox{}, gw, &fakeEvidence{})
	uc.txManager = &serialTxManager{}

	const n = 12
	var wg sync.WaitGroup
	var ok, exceeded atomic.Int32
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			in := validRefundInput()
			in.IdempotencyKey = fmt.Sprintf("ridem_%d", i)
			_, err := uc.CreateRefund(context.Background(), tTenant, in)
			switch {
			case err == nil:
				ok.Add(1)
			case errors.Is(err, paymentDomain.ErrAmountExceeds):
				exceeded.Add(1)
			default:
				t.Errorf("unexpected error: %v", err)
			}
		}(i)
	}
	wg.Wait()
	if ok.Load() != 2 || exceeded.Load() != n-2 {
		t.Errorf("400 of 1000 fits twice: %d succeeded, %d refused", ok.Load(), exceeded.Load())
	}
	if refundRepo.createCalls != 2 || len(gw.requests()) != 2 {
		t.Errorf("expected 2 refunds and 2 provider calls, got %d and %d", refundRepo.createCalls, len(gw.requests()))
	}
}

// Concurrent requests with one key create one refund. Any request that reaches
// the provider carries that refund's id and the same provider idempotency key,
// so the provider cannot make a second refund.
func TestCreateRefund_ConcurrentSameKeyCreatesOneRefund(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000))
	gw := &fakeGateway{refundResult: provider.RefundResult{Accepted: true, ProviderRefundID: "prov_rf_1"}}
	refundRepo := newFakeRefundRepo()
	uc := newUsecase(refundRepo, paymentRepo, &fakeOutbox{}, gw, &fakeEvidence{})
	uc.txManager = &serialTxManager{}

	var wg sync.WaitGroup
	ids := make([]string, 8)
	for i := range ids {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			rf, err := uc.CreateRefund(context.Background(), tTenant, validRefundInput())
			switch {
			case errors.Is(err, domain.ErrRefundInProgress):
				// Lost the dispatch lock to a request sending this refund.
			case err != nil:
				t.Errorf("unexpected error: %v", err)
			default:
				ids[i] = rf.ID
			}
		}(i)
	}
	wg.Wait()
	if refundRepo.createCalls != 1 {
		t.Fatalf("expected one refund record, got %d", refundRepo.createCalls)
	}
	var want string
	for _, id := range ids {
		if id == "" {
			continue
		}
		if want == "" {
			want = id
		}
		if id != want {
			t.Errorf("every request should return refund %s, got %s", want, id)
		}
	}
	if reqs := gw.requests(); len(reqs) != 1 {
		t.Fatalf("expected exactly one provider refund, got %d", len(reqs))
	}
	assertOneProviderRefund(t, gw, want, "ridem_1")
	if pi, _ := paymentRepo.GetByID(context.Background(), tTenant, "pi_1"); pi.Status != paymentDomain.StatusCaptured {
		t.Errorf("a 400 refund of 1000 must leave the intent CAPTURED, got %s", pi.Status)
	}
}

// While one request is waiting on the provider, every other request with the
// same key is refused as in progress and sends nothing. Once the first has
// settled, a retry returns the recorded refund without calling the provider.
func TestCreateRefund_SameKeyWhileProviderCallInFlightIsRefused(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000))
	gw := &fakeGateway{
		refundResult: provider.RefundResult{Accepted: true, ProviderRefundID: "prov_rf_1"},
		entered:      make(chan struct{}, 1),
		release:      make(chan struct{}),
	}
	refundRepo := newFakeRefundRepo()
	uc := newUsecase(refundRepo, paymentRepo, &fakeOutbox{}, gw, &fakeEvidence{})
	uc.txManager = &serialTxManager{}

	first := make(chan error, 1)
	go func() {
		_, err := uc.CreateRefund(context.Background(), tTenant, validRefundInput())
		first <- err
	}()
	<-gw.entered

	for i := 0; i < 5; i++ {
		if _, err := uc.CreateRefund(context.Background(), tTenant, validRefundInput()); !errors.Is(err, domain.ErrRefundInProgress) {
			t.Fatalf("expected ErrRefundInProgress while the provider call is in flight, got %v", err)
		}
	}
	if got := len(gw.requests()); got != 1 {
		t.Fatalf("expected one provider call in flight, got %d", got)
	}

	close(gw.release)
	if err := <-first; err != nil {
		t.Fatalf("first request: %v", err)
	}
	rf, err := uc.CreateRefund(context.Background(), tTenant, validRefundInput())
	if err != nil || rf.Status != domain.StatusCompleted {
		t.Fatalf("retry after completion: %+v, %v", rf, err)
	}
	if got := len(gw.requests()); got != 1 {
		t.Errorf("expected exactly one provider refund, got %d", got)
	}
	if refundRepo.lockBusy != 5 {
		t.Errorf("expected 5 refused dispatches, got %d", refundRepo.lockBusy)
	}
}

// A request that read the refund as PENDING before another request settled it
// must not send it again once it gets the dispatch lock.
func TestCreateRefund_DispatchRereadsTheRefundUnderTheLock(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000))
	gw := &fakeGateway{refundResult: provider.RefundResult{Accepted: true, ProviderRefundID: "prov_rf_1"}}
	refundRepo := newFakeRefundRepo()
	uc := newUsecase(refundRepo, paymentRepo, &fakeOutbox{}, gw, &fakeEvidence{})

	stale, err := uc.reserve(context.Background(), tTenant, validRefundInput())
	if err != nil || stale.Status != domain.StatusPending {
		t.Fatalf("reserve: %+v, %v", stale, err)
	}
	staleCopy := *stale
	if rf, err := uc.dispatch(context.Background(), tTenant, stale); err != nil || rf.Status != domain.StatusCompleted {
		t.Fatalf("first dispatch: %+v, %v", rf, err)
	}
	rf, err := uc.dispatch(context.Background(), tTenant, &staleCopy)
	if err != nil || rf.Status != domain.StatusCompleted {
		t.Fatalf("second dispatch: %+v, %v", rf, err)
	}
	if got := len(gw.requests()); got != 1 {
		t.Errorf("expected exactly one provider refund, got %d", got)
	}
}

// If the dispatch lock cannot be taken the provider is not called and the
// reservation stays PENDING.
func TestCreateRefund_DispatchLockErrorSendsNothing(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000))
	gw := &fakeGateway{refundResult: provider.RefundResult{Accepted: true, ProviderRefundID: "prov_rf_1"}}
	refundRepo := newFakeRefundRepo()
	refundRepo.lockErr = errors.New("connection refused")
	uc := newUsecase(refundRepo, paymentRepo, &fakeOutbox{}, gw, &fakeEvidence{})

	if _, err := uc.CreateRefund(context.Background(), tTenant, validRefundInput()); err == nil {
		t.Fatal("expected the lock error")
	}
	if got := len(gw.requests()); got != 0 {
		t.Errorf("expected no provider call, got %d", got)
	}
	pending, _ := refundRepo.FindByIdempotencyKey(context.Background(), tTenant, "ridem_1")
	if pending == nil || pending.Status != domain.StatusPending {
		t.Fatalf("expected the reservation to stay PENDING, got %+v", pending)
	}
}

// A provider answer that neither accepts, defers nor declines with a reason is
// ambiguous: it is never recorded as FAILED. The reservation stays PENDING with
// its amount held, and a retry resumes it under the same id and key.
func TestCreateRefund_AmbiguousProviderResultStaysPending(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000))
	gw := &fakeGateway{refundResult: provider.RefundResult{}}
	refundRepo := newFakeRefundRepo()
	ob := &fakeOutbox{}
	uc := newUsecase(refundRepo, paymentRepo, ob, gw, &fakeEvidence{})

	if _, err := uc.CreateRefund(context.Background(), tTenant, validRefundInput()); !errors.Is(err, provider.ErrProviderUnavailable) {
		t.Fatalf("expected ErrProviderUnavailable, got %v", err)
	}
	pending, _ := refundRepo.FindByIdempotencyKey(context.Background(), tTenant, "ridem_1")
	if pending == nil || pending.Status != domain.StatusPending {
		t.Fatalf("an ambiguous result must leave the refund PENDING, got %+v", pending)
	}
	other := validRefundInput()
	other.IdempotencyKey, other.RefundAmountMinor = "ridem_other", 700
	if _, err := uc.CreateRefund(context.Background(), tTenant, other); !errors.Is(err, paymentDomain.ErrAmountExceeds) {
		t.Fatalf("expected ErrAmountExceeds while 400 is held, got %v", err)
	}
	if ob.count() != 0 {
		t.Errorf("expected no outbox event, got %d", ob.count())
	}

	gw.set(provider.RefundResult{Accepted: true, ProviderRefundID: "prov_rf_1"}, nil)
	rf, err := uc.CreateRefund(context.Background(), tTenant, validRefundInput())
	if err != nil || rf.ID != pending.ID || rf.Status != domain.StatusCompleted {
		t.Fatalf("expected %s to complete, got %+v, %v", pending.ID, rf, err)
	}
	assertOneProviderRefund(t, gw, pending.ID, "ridem_1")
}

// The gateway production wires today refuses a refund before anything is
// stored.
func TestCreateRefund_ProductionUnconfiguredGatewayRefusesWithoutRecord(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000))
	refundRepo := newFakeRefundRepo()
	uc := &refundUsecase{
		refundRepo:  refundRepo,
		paymentRepo: paymentRepo,
		outbox:      &fakeOutbox{},
		gateway:     provideradapter.NewUnconfiguredGateway(),
		txManager:   &fakeTxManager{},
		evidence:    &fakeEvidence{},
	}
	if _, err := uc.CreateRefund(context.Background(), tTenant, validRefundInput()); !errors.Is(err, provider.ErrGatewayNotConfigured) {
		t.Fatalf("expected ErrGatewayNotConfigured, got %v", err)
	}
	if refundRepo.createCalls != 0 {
		t.Errorf("expected no refund record, got %d", refundRepo.createCalls)
	}
}

// assertOneProviderRefund checks that every provider call made for a refund
// carried its id and idempotency key.
func assertOneProviderRefund(t *testing.T, gw *fakeGateway, refundID, key string) {
	t.Helper()
	for _, r := range gw.requests() {
		if r.RefundID != refundID || r.IdempotencyKey != key {
			t.Errorf("provider call for %s/%s, want %s/%s", r.RefundID, r.IdempotencyKey, refundID, key)
		}
	}
}

// ─── GetRefund / ListByIntent ─────────────────────────────────────────────────

func TestGetRefund_NotFound(t *testing.T) {
	uc := newUsecase(newFakeRefundRepo(), newFakePaymentRepo(), &fakeOutbox{}, &fakeGateway{}, &fakeEvidence{})
	_, err := uc.GetRefund(context.Background(), tTenant, "missing")
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestGetRefund_Found(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000))
	gw := &fakeGateway{refundResult: provider.RefundResult{Accepted: true}}
	refundRepo := newFakeRefundRepo()
	uc := newUsecase(refundRepo, paymentRepo, &fakeOutbox{}, gw, &fakeEvidence{})

	created, err := uc.CreateRefund(context.Background(), tTenant, validRefundInput())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	fetched, err := uc.GetRefund(context.Background(), tTenant, created.ID)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if fetched.ID != created.ID {
		t.Errorf("expected fetched refund to match created")
	}
}

func TestListByIntent_Empty(t *testing.T) {
	uc := newUsecase(newFakeRefundRepo(), newFakePaymentRepo(), &fakeOutbox{}, &fakeGateway{}, &fakeEvidence{})
	list, err := uc.ListByIntent(context.Background(), tTenant, "pi_none")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(list) != 0 {
		t.Errorf("expected empty list, got %d", len(list))
	}
}

// A refund the simulated gateway accepted is stored and published as simulated.
func TestCreateRefund_RecordsSimulatedFlag(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000))
	gw := &fakeGateway{refundResult: provider.RefundResult{Accepted: true, ProviderRefundID: "simref_1", Simulated: true}}
	ob := &fakeOutbox{}
	uc := newUsecase(newFakeRefundRepo(), paymentRepo, ob, gw, &fakeEvidence{})

	rf, err := uc.CreateRefund(context.Background(), tTenant, validRefundInput())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !rf.Simulated {
		t.Error("refund from the simulated gateway must be marked simulated")
	}
	if ob.count() != 1 {
		t.Fatalf("expected 1 outbox event, got %d", ob.count())
	}
	if payload := string(ob.messages[0].PayloadJSON); !strings.Contains(payload, `"simulated":true`) {
		t.Errorf("refund event payload missing simulated=true: %s", payload)
	}
}
