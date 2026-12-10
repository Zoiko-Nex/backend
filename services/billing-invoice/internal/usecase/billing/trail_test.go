package billing

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/contextkeys"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/repository/tax"
)

func TestInvoiceCarriesTheRequestTrail(t *testing.T) {
	issue := time.Now().UTC()
	due := issue.AddDate(0, 0, 30)

	t.Run("IDs and actor come from the request", func(t *testing.T) {
		u := newTestUsecase(newFakeInvoiceRepository(), tax.NewNoOpClient())
		ctx := contextkeys.WithCorrelationID(context.Background(), "corr-123")
		ctx = contextkeys.WithActor(ctx, "user-42", "USER")

		inv, err := u.CreateDraftInvoice(ctx, "tenant-1", "brand-1", "bc-1", "acct-1", "cust-1",
			"INV-0001", "USD", "ROUND_HALF_UP", &issue, &due)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if inv.CorrelationID != "corr-123" || inv.CausationID != "corr-123" || inv.TraceID != "corr-123" {
			t.Fatalf("expected request correlation on the invoice, got corr=%q cause=%q trace=%q",
				inv.CorrelationID, inv.CausationID, inv.TraceID)
		}
		if inv.CreatedBy != "user-42" {
			t.Fatalf("expected the caller as creator, got %q", inv.CreatedBy)
		}
	})

	t.Run("outside a request no placeholder strings are used", func(t *testing.T) {
		u := newTestUsecase(newFakeInvoiceRepository(), tax.NewNoOpClient())
		inv, err := u.CreateDraftInvoice(context.Background(), "tenant-1", "brand-1", "bc-1", "acct-1", "cust-1",
			"INV-0002", "USD", "ROUND_HALF_UP", &issue, &due)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		for name, v := range map[string]string{"correlation": inv.CorrelationID, "causation": inv.CausationID, "trace": inv.TraceID, "workflow": inv.WorkflowID} {
			if strings.HasSuffix(v, "-default") {
				t.Fatalf("%s ID is still a placeholder: %q", name, v)
			}
		}
		if inv.CorrelationID == "" {
			t.Fatalf("a correlation ID must be minted when none is in context")
		}
		if inv.CreatedBy != "system" {
			t.Fatalf("expected actor system outside a request, got %q", inv.CreatedBy)
		}
	})
}
