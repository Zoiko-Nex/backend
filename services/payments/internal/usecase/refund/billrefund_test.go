package refund

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"zoikonex/payments/internal/domain/provider"
	domain "zoikonex/payments/internal/domain/refund"
)

// A payment that paid a bill is refunded only by billing, and only for that bill.
func TestBillPaymentIsRefundedOnlyFromItsBill(t *testing.T) {
	for name, c := range map[string]struct {
		paid, asked string
		want        error
	}{
		"by hand":           {"inv_1", "", domain.ErrBillPayment},
		"another bill":      {"inv_1", "inv_2", domain.ErrNotThisBill},
		"not a bill at all": {"", "inv_1", domain.ErrNotThisBill},
		"its own bill":      {"inv_1", "inv_1", nil},
		"no bill, by hand":  {"", "", nil},
	} {
		pi := capturedIntent(1000)
		pi.InvoiceID = c.paid
		payments := newFakePaymentRepo()
		payments.put(pi)
		gw := &fakeGateway{refundResult: provider.RefundResult{Accepted: true, ProviderRefundID: "rf"}}
		ob := &fakeOutbox{}
		in := validRefundInput()
		in.BillInvoiceID = c.asked
		_, err := newUsecase(newFakeRefundRepo(), payments, ob, gw, &fakeEvidence{}).CreateRefund(context.Background(), tTenant, in)
		if !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
		if err != nil || c.paid == "" {
			continue
		}
		var e struct {
			Payload struct {
				InvoiceID      string `json:"invoice_id"`
				IdempotencyKey string `json:"idempotency_key"`
				EvidenceID     string `json:"evidence_id"`
			} `json:"payload"`
		}
		if err := json.Unmarshal([]byte(ob.messages[len(ob.messages)-1].PayloadJSON), &e); err != nil {
			t.Fatal(err)
		}
		if e.Payload.InvoiceID != c.paid || e.Payload.IdempotencyKey != in.IdempotencyKey || e.Payload.EvidenceID == "" {
			t.Errorf("billing cannot record it: %+v", e.Payload)
		}
	}
}
