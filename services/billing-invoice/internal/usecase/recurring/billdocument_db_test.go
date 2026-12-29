package recurring

import (
	"bytes"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/billing"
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

	_, err := b.PublishBillDetails(b.ctx, dom.BillDetails{TenantID: b.tenant, BrandID: b.brand, BrandName: "Example Mobile",
		Address: "1 Example Street", SupportEmail: "help@example.com", PublishedBy: "owner", Reason: "r"})
	b.wants("no legal seller", err, dom.ErrInvalid)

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

// No bill is issued, by a person or automatically, until the brand says who its
// bills come from. The bills wait and are issued afterwards.
func TestDBNoBillWithoutDetails(t *testing.T) {
	for name, auto := range map[string]bool{"automatic": true, "by a person": false} {
		t.Run(name, func(t *testing.T) { noBillWithoutDetails(t, auto) })
	}
}

func noBillWithoutDetails(t *testing.T, auto bool) {
	b := newBareBench(t, auto)
	account := uuid.NewString()
	b.plan(b.product(2000), account, uuid.NewString())
	b.now = time.Date(2027, 2, 1, 17, 0, 0, 0, time.UTC)
	s := dom.Settings{TenantID: b.tenant, BrandID: b.brand, Timezone: "America/New_York", Enabled: true, AutoIssue: auto, ApprovedBy: "approver"}
	err := b.BillBrand(b.ctx, s)
	if auto {
		b.wants("automatic issue", err, dom.ErrNoBillDetails)
	} else {
		b.must(err)
	}
	runs, err := b.Runs(b.ctx, b.tenant, b.brand)
	b.must(err)
	_, err = b.ApproveRun(b.ctx, b.tenant, runs[0].ID, "boss")
	b.wants("approve", err, dom.ErrNoBillDetails)
	if inv := b.bill1(account, 2); inv.Status != billing.StatusPendingApproval {
		t.Fatalf("status %s", inv.Status)
	}
	_, _, err = b.BillPDF(b.ctx, b.tenant, b.bill1(account, 2).InvoiceID)
	b.wants("pdf", err, dom.ErrNoBillDetails)

	b.details("Example Mobile Inc.")
	if !auto {
		_, err = b.ApproveRun(b.ctx, b.tenant, runs[0].ID, "boss")
		b.must(err)
	}
	b.must(b.BillBrand(b.ctx, s))
	if inv := b.bill1(account, 2); inv.Status != billing.StatusIssued {
		t.Fatalf("status %s", inv.Status)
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
