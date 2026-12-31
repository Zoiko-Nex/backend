package kafka

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

const settlementEvent = "payment.settlement.recorded.v1"

// Settlements marks invoices paid.
func Settlements(s Settler) Feed {
	return Feed{Topic: "payment-events", Group: "billing-invoice-settlements", Alert: "SETTLEMENT_NOT_RECORDED",
		Handle: func(ctx context.Context, value []byte) error { return Handle(ctx, s, value) }, Final: final}
}

// Settler records settled money against an invoice; repeating one is harmless.
type Settler interface {
	Settle(ctx context.Context, tenantID, invoiceID, settlementID, paymentID string, amount int64, currency string, at time.Time) error
}

type settlement struct {
	SettlementID     string    `json:"settlement_id"`
	InvoiceID        string    `json:"invoice_id"`
	PaymentIntentID  string    `json:"payment_intent_id"`
	AmountMinorUnits int64     `json:"invoice_amount_minor_units"`
	CurrencyCode     string    `json:"invoice_currency_code"`
	Simulated        bool      `json:"simulated"`
	SettledAt        time.Time `json:"settled_at"`
}

// Handle applies one message. A message that is not a real settlement of an
// invoice is skipped.
func Handle(ctx context.Context, s Settler, value []byte) error {
	e, err := open(value)
	if err != nil {
		return err
	}
	if e.EventName != settlementEvent {
		return nil
	}
	var p settlement
	if err := json.Unmarshal(e.Payload, &p); err != nil {
		return dom.Invalid("the settlement is not readable: %v", err)
	}
	if p.InvoiceID == "" || p.Simulated {
		return nil
	}
	if uuid.Validate(e.TenantID) != nil || uuid.Validate(p.InvoiceID) != nil ||
		(p.PaymentIntentID != "" && uuid.Validate(p.PaymentIntentID) != nil) {
		return dom.Invalid("tenant_id, invoice_id and payment_intent_id must be UUIDs")
	}
	return s.Settle(e.context(ctx), e.TenantID, p.InvoiceID, p.SettlementID, p.PaymentIntentID, p.AmountMinorUnits, p.CurrencyCode, p.SettledAt)
}
