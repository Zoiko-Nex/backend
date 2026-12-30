package settlement

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	paymentDomain "zoikonex/payments/internal/domain/payment"
	domain "zoikonex/payments/internal/domain/settlement"
)

const tTenant = "tn_1"

func newUsecase(settlementRepo *fakeSettlementRepo, paymentRepo *fakePaymentRepo, ob *fakeOutbox, ev *fakeEvidence) *settlementUsecase {
	return &settlementUsecase{
		settlementRepo: settlementRepo,
		paymentRepo:    paymentRepo,
		outbox:         ob,
		txManager:      &fakeTxManager{},
		evidence:       ev,
	}
}

func capturedIntent(amountMinor int64, currency string) *paymentDomain.PaymentIntent {
	return &paymentDomain.PaymentIntent{
		ID:                  "pi_1",
		TenantID:            tTenant,
		AccountID:           "acc_1",
		CustomerID:          "cust_1",
		DataResidencyRegion: "us-east-1",
		Status:              paymentDomain.StatusCaptured,
		AmountMinorUnits:    amountMinor,
		CurrencyCode:        currency,
		ProviderName:        "STRIPE",
		Version:             2,
	}
}

func validRecordInput() RecordInput {
	return RecordInput{
		PaymentIntentID:  "pi_1",
		ProviderName:     "STRIPE",
		GrossAmountMinor: 1000,
		FeeAmountMinor:   30,
		CurrencyCode:     "USD",
	}
}

// ─── Happy path ───────────────────────────────────────────────────────────────

func TestRecordSettlement_HappyPath(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000, "USD"))
	settlementRepo := newFakeSettlementRepo()
	ob := &fakeOutbox{}
	ev := &fakeEvidence{evidenceID: "ev_settle_1"}
	uc := newUsecase(settlementRepo, paymentRepo, ob, ev)

	s, err := uc.RecordSettlement(context.Background(), tTenant, validRecordInput())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if s.NetAmountMinor != 970 {
		t.Errorf("expected net 970, got %d", s.NetAmountMinor)
	}
	if s.EvidenceID != "ev_settle_1" {
		t.Errorf("expected evidence id to be stamped")
	}
	if settlementRepo.createCalls != 1 {
		t.Errorf("expected 1 settlement Create call, got %d", settlementRepo.createCalls)
	}
	pi, _ := paymentRepo.GetByID(context.Background(), tTenant, "pi_1")
	if pi.Status != paymentDomain.StatusSettled {
		t.Errorf("expected intent to transition to SETTLED, got %s", pi.Status)
	}
	if ob.count() != 1 {
		t.Errorf("expected 1 outbox event, got %d", ob.count())
	}
}

// ─── Illegal state ────────────────────────────────────────────────────────────

func TestRecordSettlement_IllegalFromNonCapturedStatus(t *testing.T) {
	tests := []string{
		paymentDomain.StatusCreated,
		paymentDomain.StatusAuthorised,
		paymentDomain.StatusSettled,
		paymentDomain.StatusRefunded,
		paymentDomain.StatusVoided,
		paymentDomain.StatusFailed,
	}
	for _, status := range tests {
		t.Run(status, func(t *testing.T) {
			paymentRepo := newFakePaymentRepo()
			pi := capturedIntent(1000, "USD")
			pi.Status = status
			paymentRepo.put(pi)
			uc := newUsecase(newFakeSettlementRepo(), paymentRepo, &fakeOutbox{}, &fakeEvidence{})

			_, err := uc.RecordSettlement(context.Background(), tTenant, validRecordInput())
			if !errors.Is(err, paymentDomain.ErrIllegalTransition) {
				t.Fatalf("expected ErrIllegalTransition for status %s, got %v", status, err)
			}
		})
	}
}

func TestRecordSettlement_IntentNotFound(t *testing.T) {
	uc := newUsecase(newFakeSettlementRepo(), newFakePaymentRepo(), &fakeOutbox{}, &fakeEvidence{})
	_, err := uc.RecordSettlement(context.Background(), tTenant, validRecordInput())
	if !errors.Is(err, paymentDomain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

// ─── Currency / FX handling ───────────────────────────────────────────────────

func TestRecordSettlement_CrossCurrencyRequiresFXRate(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000, "USD"))
	uc := newUsecase(newFakeSettlementRepo(), paymentRepo, &fakeOutbox{}, &fakeEvidence{})

	in := validRecordInput()
	in.CurrencyCode = "EUR" // differs from intent's USD
	_, err := uc.RecordSettlement(context.Background(), tTenant, in)
	if !errors.Is(err, domain.ErrFXRateRequired) {
		t.Fatalf("expected ErrFXRateRequired, got %v", err)
	}
}

func TestRecordSettlement_CrossCurrencyWithFXRateSucceeds(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000, "USD"))
	uc := newUsecase(newFakeSettlementRepo(), paymentRepo, &fakeOutbox{}, &fakeEvidence{})

	ts := time.Now().UTC()
	in := validRecordInput()
	in.CurrencyCode = "EUR"
	in.FXRateID = "fx_1"
	in.FXRateValue = "0.92"
	in.FXRateSource = "ECB"
	in.FXRateTimestamp = &ts

	s, err := uc.RecordSettlement(context.Background(), tTenant, in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if s.CurrencyCode != "EUR" {
		t.Errorf("expected settlement currency EUR, got %s", s.CurrencyCode)
	}
	pi, _ := paymentRepo.GetByID(context.Background(), tTenant, "pi_1")
	if pi.FX == nil {
		t.Fatalf("expected FX snapshot to be recorded on the intent")
	}
	if pi.FX.RateID != "fx_1" || pi.FX.BaseCurrency != "USD" || pi.FX.TargetCurrency != "EUR" {
		t.Errorf("expected FX snapshot to capture base/target/rate id, got %+v", pi.FX)
	}
}

func TestRecordSettlement_EmptyCurrencyDefaultsToIntentCurrency(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000, "GBP"))
	uc := newUsecase(newFakeSettlementRepo(), paymentRepo, &fakeOutbox{}, &fakeEvidence{})

	in := validRecordInput()
	in.CurrencyCode = ""
	s, err := uc.RecordSettlement(context.Background(), tTenant, in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if s.CurrencyCode != "GBP" {
		t.Errorf("expected settlement currency to default to intent currency GBP, got %s", s.CurrencyCode)
	}
}

// ─── Reconciliation mismatch scenarios ────────────────────────────────────────

// TestRecordSettlement_GrossDoesNotMatchCapturedAmount documents current
// behavior: the usecase does not reject a settlement whose gross amount
// differs from the payment intent's captured amount (e.g. a partial
// settlement or a provider fee schedule anomaly). This is a reconciliation
// signal that must be caught downstream (Revenue Assurance), not a hard
// domain-layer rejection.
func TestRecordSettlement_GrossDoesNotMatchCapturedAmount(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000, "USD"))
	uc := newUsecase(newFakeSettlementRepo(), paymentRepo, &fakeOutbox{}, &fakeEvidence{})

	in := validRecordInput()
	in.GrossAmountMinor = 500 // half of the captured 1000 — a mismatch
	s, err := uc.RecordSettlement(context.Background(), tTenant, in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if s.GrossAmountMinor != 500 {
		t.Errorf("expected gross to be recorded as provided, got %d", s.GrossAmountMinor)
	}
	pi, _ := paymentRepo.GetByID(context.Background(), tTenant, "pi_1")
	if pi.SettledAmountMinorUnits != s.NetAmountMinor {
		t.Errorf("expected settled amount on intent to equal settlement net, got %d vs %d", pi.SettledAmountMinorUnits, s.NetAmountMinor)
	}
}

func TestRecordSettlement_NegativeAmountsRejected(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000, "USD"))
	uc := newUsecase(newFakeSettlementRepo(), paymentRepo, &fakeOutbox{}, &fakeEvidence{})

	in := validRecordInput()
	in.GrossAmountMinor = -10
	_, err := uc.RecordSettlement(context.Background(), tTenant, in)
	if !errors.Is(err, domain.ErrNegativeAmount) {
		t.Fatalf("expected ErrNegativeAmount, got %v", err)
	}
}

// ─── Evidence / outbox failure paths ──────────────────────────────────────────

func TestRecordSettlement_EvidenceAppendFailureAbortsSettlement(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000, "USD"))
	settlementRepo := newFakeSettlementRepo()
	ev := &fakeEvidence{appendErr: errors.New("evidence ledger unavailable")}
	uc := newUsecase(settlementRepo, paymentRepo, &fakeOutbox{}, ev)

	_, err := uc.RecordSettlement(context.Background(), tTenant, validRecordInput())
	if err == nil {
		t.Fatalf("expected error when evidence append fails")
	}
	if settlementRepo.createCalls != 0 {
		t.Errorf("expected no settlement to be persisted when evidence append fails, got %d", settlementRepo.createCalls)
	}
	pi, _ := paymentRepo.GetByID(context.Background(), tTenant, "pi_1")
	if pi.Status != paymentDomain.StatusCaptured {
		t.Errorf("expected intent to remain CAPTURED when settlement evidence fails, got %s", pi.Status)
	}
}

func TestRecordSettlement_OutboxWriteFailurePropagatesError(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000, "USD"))
	settlementRepo := newFakeSettlementRepo()
	ob := &fakeOutbox{createErr: errors.New("outbox insert failed")}
	uc := newUsecase(settlementRepo, paymentRepo, ob, &fakeEvidence{})

	_, err := uc.RecordSettlement(context.Background(), tTenant, validRecordInput())
	if err == nil {
		t.Fatalf("expected error when outbox write fails")
	}
}

// ─── GetSettlement / ListByIntent ─────────────────────────────────────────────

func TestGetSettlement_NotFound(t *testing.T) {
	uc := newUsecase(newFakeSettlementRepo(), newFakePaymentRepo(), &fakeOutbox{}, &fakeEvidence{})
	_, err := uc.GetSettlement(context.Background(), tTenant, "missing")
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestGetSettlement_Found(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	paymentRepo.put(capturedIntent(1000, "USD"))
	uc := newUsecase(newFakeSettlementRepo(), paymentRepo, &fakeOutbox{}, &fakeEvidence{})

	created, err := uc.RecordSettlement(context.Background(), tTenant, validRecordInput())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	fetched, err := uc.GetSettlement(context.Background(), tTenant, created.ID)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if fetched.ID != created.ID {
		t.Errorf("expected fetched settlement to match created")
	}
}

func TestListByIntent_Empty(t *testing.T) {
	uc := newUsecase(newFakeSettlementRepo(), newFakePaymentRepo(), &fakeOutbox{}, &fakeEvidence{})
	list, err := uc.ListByIntent(context.Background(), tTenant, "pi_none")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(list) != 0 {
		t.Errorf("expected empty list, got %d", len(list))
	}
}

// Billing marks the invoice paid from this event alone: the amount is what the
// customer paid, before the provider's fee, in the invoice's currency.
func TestSettlementEventNamesTheInvoiceItPaid(t *testing.T) {
	paymentRepo := newFakePaymentRepo()
	pi := capturedIntent(1000, "USD")
	pi.InvoiceID = "inv_1"
	paymentRepo.put(pi)
	ob := &fakeOutbox{}
	uc := newUsecase(newFakeSettlementRepo(), paymentRepo, ob, &fakeEvidence{evidenceID: "ev"})
	s, err := uc.RecordSettlement(context.Background(), tTenant, validRecordInput())
	if err != nil {
		t.Fatal(err)
	}
	var e struct {
		EventName string `json:"event_name"`
		Payload   struct {
			SettlementID string `json:"settlement_id"`
			InvoiceID    string `json:"invoice_id"`
			Amount       int64  `json:"invoice_amount_minor_units"`
			Currency     string `json:"invoice_currency_code"`
			Net          int64  `json:"net_amount_minor_units"`
		} `json:"payload"`
	}
	if err := json.Unmarshal([]byte(ob.messages[0].PayloadJSON), &e); err != nil {
		t.Fatal(err)
	}
	if e.EventName != paymentDomain.EventSettlementRecorded || e.Payload.SettlementID != s.ID || e.Payload.InvoiceID != "inv_1" ||
		e.Payload.Amount != 1000 || e.Payload.Currency != "USD" || e.Payload.Net != 970 {
		t.Fatalf("event: %+v", e)
	}
}
