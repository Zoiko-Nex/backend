package kafka

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/google/uuid"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

const refundEvent = "payment.refund.completed.v1"

// Refunder records money that went back to a customer; repeating one is harmless.
type Refunder interface {
	RefundPaid(ctx context.Context, tenantID, refundID, invoiceID string, amount int64, currency, evidenceID string) (*dom.BillRefund, error)
}

// Refunds records bill refunds payments has finished, also those whose answer
// never reached billing.
func Refunds(s Refunder) Feed {
	return Feed{Topic: "payment-events", Group: "billing-invoice-refunds", Alert: "REFUND_NOT_RECORDED",
		Handle: func(ctx context.Context, value []byte) error { return handleRefund(ctx, s, value) }, Final: final}
}

func handleRefund(ctx context.Context, s Refunder, value []byte) error {
	e, err := open(value)
	if err != nil {
		return err
	}
	if e.EventName != refundEvent {
		return nil
	}
	var p struct {
		InvoiceID        string `json:"invoice_id"`
		IdempotencyKey   string `json:"idempotency_key"`
		AmountMinorUnits int64  `json:"refund_amount_minor_units"`
		CurrencyCode     string `json:"currency_code"`
		Status           string `json:"status"`
		EvidenceID       string `json:"evidence_id"`
		Simulated        bool   `json:"simulated"`
	}
	if err := json.Unmarshal(e.Payload, &p); err != nil {
		return dom.Invalid("the refund is not readable: %v", err)
	}
	// Only a finished refund of a bill: payments also sends this event while
	// the provider is still working.
	if p.InvoiceID == "" || p.Simulated || p.Status != "COMPLETED" {
		return nil
	}
	id, ours := strings.CutPrefix(p.IdempotencyKey, dom.RefundKey)
	if !ours || uuid.Validate(id) != nil || uuid.Validate(e.TenantID) != nil || uuid.Validate(p.InvoiceID) != nil {
		return dom.Invalid("a refund of invoice %s did not come from billing", p.InvoiceID)
	}
	_, err = s.RefundPaid(e.context(ctx), e.TenantID, id, p.InvoiceID, p.AmountMinorUnits, p.CurrencyCode, p.EvidenceID)
	return err
}
