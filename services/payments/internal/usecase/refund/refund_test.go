package refund

import (
	"strings"
	"context"
	"errors"
	"testing"

	paymentDomain "zoikonex/payments/internal/domain/payment"
	"zoikonex/payments/internal/domain/provider"
	domain "zoikonex/payments/internal/domain/refund"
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

// With no real gateway configured, a refund is refused and nothing is stored.
func TestCreateRefund_GatewayNotConfiguredRefusesWithoutRecord(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000))
	gw := &fakeGateway{refundErr: provider.ErrGatewayNotConfigured}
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
	if len(ob.messages) != 0 {
		t.Errorf("expected no outbox event, got %d", len(ob.messages))
	}
}

func TestCreateRefund_EvidenceAppendFailureAbortsRefund(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000))
	gw := &fakeGateway{refundResult: provider.RefundResult{Accepted: true, ProviderRefundID: "prov_rf_1"}}
	ev := &fakeEvidence{appendErr: errors.New("evidence ledger unavailable")}
	refundRepo := newFakeRefundRepo()
	uc := newUsecase(refundRepo, paymentRepo, &fakeOutbox{}, gw, ev)

	_, err := uc.CreateRefund(context.Background(), tTenant, validRefundInput())
	if err == nil {
		t.Fatalf("expected error when evidence append fails")
	}
	if refundRepo.createCalls != 0 {
		t.Errorf("expected no refund to be persisted when evidence append fails, got %d", refundRepo.createCalls)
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
