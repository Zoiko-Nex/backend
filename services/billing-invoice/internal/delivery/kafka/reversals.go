package kafka

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

const reversalEvent = "payment.chargeback.recorded.v1"

// Reverser records a payment the customer's bank is taking back; repeating one
// is harmless.
type Reverser interface {
	ReversePayment(ctx context.Context, tenantID, invoiceID, paymentID, reference string, amount int64, currency string, at time.Time) error
}

// Reversals records bank reversals of bill payments.
func Reversals(s Reverser) Feed {
	return Feed{Topic: "payment-events", Group: "billing-invoice-reversals", Alert: "BANK_REVERSAL_NOT_RECORDED",
		Handle: func(ctx context.Context, value []byte) error { return handleReversal(ctx, s, value) }, Final: final}
}

func handleReversal(ctx context.Context, s Reverser, value []byte) error {
	e, err := open(value)
	if err != nil {
		return err
	}
	if e.EventName != reversalEvent {
		return nil
	}
	var p struct {
		InvoiceID        *string   `json:"invoice_id"`
		PaymentIntentID  string    `json:"payment_intent_id"`
		ProviderEventID  string    `json:"provider_event_id"`
		AmountMinorUnits int64     `json:"amount_minor_units"`
		CurrencyCode     string    `json:"currency_code"`
		Timestamp        time.Time `json:"timestamp"`
	}
	if err := json.Unmarshal(e.Payload, &p); err != nil {
		return dom.Invalid("the bank reversal is not readable: %v", err)
	}
	if p.InvoiceID == nil {
		return dom.Invalid("the bank reversal of payment %s does not say which bill it paid", p.PaymentIntentID)
	}
	if *p.InvoiceID == "" { // not a payment of a bill
		return nil
	}
	if uuid.Validate(e.TenantID) != nil || uuid.Validate(*p.InvoiceID) != nil || uuid.Validate(p.PaymentIntentID) != nil || p.Timestamp.IsZero() {
		return dom.Invalid("the bank reversal of invoice %s is incomplete", *p.InvoiceID)
	}
	return s.ReversePayment(e.context(ctx), e.TenantID, *p.InvoiceID, p.PaymentIntentID, p.ProviderEventID, p.AmountMinorUnits, p.CurrencyCode, p.Timestamp)
}
