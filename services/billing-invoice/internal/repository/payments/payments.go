// Package payments asks the payments service to send an approved bill refund
// back to the customer, as this service's own platform account.
package payments

import (
	"context"
	"net/http"
	"net/url"

	"github.com/zoiko/zoikonex/packages/platform/serviceclient"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/usecase/recurring"
)

type Refunds struct{ Client *serviceclient.Client }

func (c Refunds) Send(ctx context.Context, r *dom.BillRefund) (recurring.RefundAnswer, error) {
	var a struct {
		Status     string `json:"status"`
		EvidenceID string `json:"evidence_id"`
		// On a FAILED refund payments keeps the provider's reason here.
		Description string `json:"reason_description"`
		Simulated   bool   `json:"simulated"`
	}
	err := c.Client.Do(ctx, http.MethodPost, r.TenantID, "/v1/payment-intents/"+url.PathEscape(r.PaymentID)+"/bill-refunds", map[string]any{
		"invoice_id": r.InvoiceID, "refund_amount_minor_units": r.Amount, "currency_code": r.CurrencyCode,
		"reason_code": r.Case, "reason_description": r.Reason, "idempotency_key": dom.RefundKey + r.ID}, &a)
	return recurring.RefundAnswer{Status: a.Status, EvidenceID: a.EvidenceID, FailureReason: a.Description, Simulated: a.Simulated}, err
}
