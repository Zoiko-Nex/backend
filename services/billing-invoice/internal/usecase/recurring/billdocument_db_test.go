package recurring

import (
	"bytes"
	"testing"

	"github.com/google/uuid"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

func (b *bench) details(legal string) *dom.BillDetails {
	b.t.Helper()
	d, err := b.PublishBillDetails(b.ctx, dom.BillDetails{TenantID: b.tenant, BrandID: b.brand, BrandName: "Example Mobile", LegalName: legal,
		Address: "1 Example Street", SupportEmail: "help@example.com", PublishedBy: "owner", Reason: "signed terms"})
	b.must(err)
	return d
}

// An issued bill's PDF is made once and never changes, whatever is published
// later; a bill waiting for approval gives a copy that is not kept.
func TestDBBillPDF(t *testing.T) {
	b := newBench(t, true)
	account := uuid.NewString()
	b.plan(b.product(2000), account, uuid.NewString())
	b.bill(2)
	inv := b.bill1(account, 2)

	_, _, err := b.BillPDF(b.ctx, b.tenant, inv.InvoiceID)
	b.wants("no bill details", err, dom.ErrNoBillDetails)
	_, err = b.PublishBillDetails(b.ctx, dom.BillDetails{TenantID: b.tenant, BrandID: b.brand, BrandName: "Example Mobile",
		Address: "1 Example Street", SupportEmail: "help@example.com", PublishedBy: "owner", Reason: "r"})
	b.wants("no legal seller", err, dom.ErrInvalid)

	b.details("First Inc.")
	_, _, err = b.BillPDF(b.ctx, uuid.NewString(), inv.InvoiceID)
	b.wants("another tenant", err, dom.ErrNotFound)
	first, number, err := b.BillPDF(b.ctx, b.tenant, inv.InvoiceID)
	b.must(err)
	if number != inv.InvoiceNumber || !bytes.HasPrefix(first, []byte("%PDF-")) {
		t.Fatalf("number %q, %d bytes", number, len(first))
	}
	if d := b.details("Second Inc."); d.Version != 2 {
		t.Fatalf("version %d", d.Version)
	}
	b.now = b.now.AddDate(0, 0, 3)
	again, _, err := b.BillPDF(b.ctx, b.tenant, inv.InvoiceID)
	b.must(err)
	if !bytes.Equal(first, again) {
		t.Fatal("the kept PDF changed")
	}
	for _, q := range []string{`UPDATE billing.invoice_documents SET pdf = '' WHERE invoice_id = $1`,
		`DELETE FROM billing.invoice_documents WHERE invoice_id = $1`,
		`DELETE FROM billing.bill_details WHERE details_id = (SELECT details_id FROM billing.invoice_documents WHERE invoice_id = $1)`} {
		if _, err := b.pool.Exec(b.ctx, q, inv.InvoiceID); err == nil {
			t.Fatalf("allowed: %s", q)
		}
	}
	items, err := b.Invoices.GetInvoiceLineItems(b.ctx, inv.InvoiceID)
	b.must(err)
	if len(items) == 0 || len(items[0].TaxBreakdown) != 1 || items[0].TaxBreakdown[0].Name != "Test tax" {
		t.Fatalf("the taxes behind the line were lost: %+v", items)
	}
}

func TestDBDraftBillPDFIsNotKept(t *testing.T) {
	b := newBench(t, false)
	account := uuid.NewString()
	b.plan(b.product(2000), account, uuid.NewString())
	b.details("Example Mobile Inc.")
	b.bill(2)
	inv := b.bill1(account, 2)
	_, _, err := b.BillPDF(b.ctx, b.tenant, inv.InvoiceID)
	b.must(err)
	kept, err := b.Repo.BillPDF(b.ctx, b.tenant, inv.InvoiceID)
	b.must(err)
	if kept != nil {
		t.Fatal("a copy of an unapproved bill was kept")
	}
}
