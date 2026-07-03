package payment

import (
	"testing"
	"time"
)

func TestNewTransitionEvent(t *testing.T) {
	pi := &PaymentIntent{
		ID:                "pi_1",
		TenantID:          "tn_1",
		DataResidencyRegion: "us-east-1",
		Status:            StatusCaptured,
		ProviderPaymentID: "prov_pay_1",
		CurrencyCode:      "USD",
		CorrelationID:     "corr_1",
	}
	ev := NewTransitionEvent(pi, EventCapture, StatusAuthorised, 1000)

	if ev.PaymentIntentID != "pi_1" {
		t.Errorf("expected payment intent id to propagate")
	}
	if ev.TenantID != "tn_1" {
		t.Errorf("expected tenant id to propagate")
	}
	if ev.EventType != EventCapture {
		t.Errorf("expected event type CAPTURE, got %s", ev.EventType)
	}
	if ev.FromStatus != StatusAuthorised {
		t.Errorf("expected from status AUTHORISED, got %s", ev.FromStatus)
	}
	if ev.ToStatus != StatusCaptured {
		t.Errorf("expected to status to reflect intent's current status, got %s", ev.ToStatus)
	}
	if ev.ProviderEventID != "prov_pay_1" {
		t.Errorf("expected provider event id to propagate from provider payment id")
	}
	if ev.EventAmountMinor != 1000 {
		t.Errorf("expected amount to propagate, got %d", ev.EventAmountMinor)
	}
	if ev.CurrencyCode != "USD" {
		t.Errorf("expected currency to propagate")
	}
	if ev.CorrelationID != "corr_1" {
		t.Errorf("expected correlation id to propagate")
	}
	if ev.OccurredAt.IsZero() {
		t.Errorf("expected OccurredAt to be set")
	}
}

func TestIntentEvent(t *testing.T) {
	now := time.Now().UTC()
	pi := &PaymentIntent{
		ID:                "pi_1",
		TenantID:          "tn_1",
		BrandID:           "brand_1",
		InvoiceID:         "inv_1",
		AccountID:         "acc_1",
		CustomerID:        "cust_1",
		PaymentRail:       "CARD",
		ProviderName:      "STRIPE",
		Status:            StatusCaptured,
		AmountMinorUnits:  1000,
		CurrencyCode:      "USD",
		ProviderPaymentID: "prov_pay_1",
		FailureReason:     "",
		UpdatedAt:         now,
	}
	ev := pi.Event()
	if ev.PaymentIntentID != pi.ID || ev.TenantID != pi.TenantID || ev.AccountID != pi.AccountID {
		t.Errorf("expected identifying fields to propagate, got %+v", ev)
	}
	if ev.Status != StatusCaptured {
		t.Errorf("expected status to propagate")
	}
	if ev.AmountMinorUnits != 1000 || ev.CurrencyCode != "USD" {
		t.Errorf("expected money fields to propagate exactly")
	}
	if ev.ProviderPayment != "prov_pay_1" {
		t.Errorf("expected provider payment id to propagate")
	}
	if !ev.Timestamp.Equal(now) {
		t.Errorf("expected timestamp to be intent's UpdatedAt")
	}
}
