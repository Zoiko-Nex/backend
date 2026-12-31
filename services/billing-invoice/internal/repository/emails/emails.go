// Package emails asks customer-account to email bills and credit notes in the brand's own
// wording, as this service's own platform account.
package emails

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/serviceclient"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/billing"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

type Client struct{ Service *serviceclient.Client }

func (c Client) SendBill(ctx context.Context, inv *billing.Invoice) (dom.BillEmail, error) {
	facts := map[string]any{"bill_id": inv.InvoiceID, "invoice_number": inv.InvoiceNumber,
		"bill_total_minor_units": inv.TotalMinorUnits, "currency_code": inv.CurrencyCode}
	due := inv.DueDate
	if due == nil {
		due = inv.IssueDate
	}
	if due != nil {
		facts["due_on"] = due.Format(time.DateOnly)
	}
	return c.ask(ctx, inv, "BILL_READY", "bill:"+inv.InvoiceID, facts)
}

func (c Client) SendCreditNote(ctx context.Context, inv *billing.Invoice, n *billing.Note) (dom.BillEmail, error) {
	return c.ask(ctx, inv, "CREDIT_NOTE", "credit-note:"+n.ID, map[string]any{"bill_id": inv.InvoiceID, "invoice_number": inv.InvoiceNumber,
		"note_id": n.ID, "note_number": n.Number, "credit_total_minor_units": n.Total, "currency_code": inv.CurrencyCode})
}

func (c Client) ask(ctx context.Context, inv *billing.Invoice, kind, reference string, facts map[string]any) (dom.BillEmail, error) {
	var e dom.BillEmail
	err := c.Service.Do(ctx, http.MethodPost, inv.TenantID, "/v1/message-requests", map[string]any{"brand_id": inv.BrandID,
		"account_id": inv.AccountID, "kind": kind, "reference": reference, "facts": facts}, &e)
	var se *serviceclient.StatusError
	switch {
	case errors.As(err, &se) && se.Code != "" && (se.Status == http.StatusBadRequest || se.Status == http.StatusNotFound || se.Status == http.StatusConflict):
		return e, fmt.Errorf("%w: this email was refused: %s", dom.ErrConflict, se.Code)
	case err != nil:
		return e, fmt.Errorf("%w: %v", dom.ErrEmailUnavailable, err)
	case e.MessageID == "" || e.Status == "":
		return e, fmt.Errorf("%w: no answer from /v1/message-requests", dom.ErrEmailUnavailable)
	}
	return e, nil
}
