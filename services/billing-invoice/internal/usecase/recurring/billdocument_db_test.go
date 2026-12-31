package recurring

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/png"
	"strings"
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

type mailbox struct {
	asked  []string
	answer dom.BillEmail
	err    error
}

func (m *mailbox) SendBill(_ context.Context, inv *billing.Invoice) (dom.BillEmail, error) {
	m.asked = append(m.asked, inv.InvoiceID)
	return m.answer, m.err
}

func (m *mailbox) SendCreditNote(_ context.Context, _ *billing.Invoice, n *billing.Note) (dom.BillEmail, error) {
	m.asked = append(m.asked, n.ID)
	return m.answer, m.err
}

// A credit note is asked about until its email has left; a cancelled one is not.
func TestDBCreditNotesAreEmailed(t *testing.T) {
	b := newBench(t, true)
	account := uuid.NewString()
	b.plan(b.product(2000), account, uuid.NewString())
	b.bill(2)
	inv := b.bill1(account, 2)
	add := func(number string) (id string) {
		b.must(b.Tx.WithinTransaction(b.ctx, func(ctx context.Context) (err error) {
			id, err = b.credit(ctx, inv, number, "REFUND_OTHER", "staff words", "ev", 100, true)
			return err
		}))
		return id
	}
	stands, cancelled := add("CN-1"), add("CN-2")
	_, err := b.pool.Exec(b.ctx, `UPDATE billing.credit_notes SET status = 'VOIDED' WHERE credit_note_id = $1`, cancelled)
	b.must(err)
	b.now = time.Now().UTC()
	box := &mailbox{answer: dom.BillEmail{MessageID: uuid.NewString(), Status: dom.EmailQueued}}
	b.Emails = box
	send := func(want int, moving bool) {
		t.Helper()
		box.asked = nil
		got, err := b.EmailCreditNotes(b.ctx, b.tenant, b.brand)
		if err != nil || got != moving || len(box.asked) != want || (want == 1 && box.asked[0] != stands) {
			t.Fatalf("asked %v, moving %v, %v", box.asked, got, err)
		}
	}
	send(1, true)
	send(1, false)
	box.answer.Status = dom.EmailAccepted
	send(1, false)
	send(0, false)

	pdf, number, err := b.IssuedCreditNotePDF(b.ctx, b.tenant, inv.InvoiceID, stands)
	if b.must(err); number != "CN-1" || !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		t.Fatalf("number %q", number)
	}
	_, _, err = b.IssuedCreditNotePDF(b.ctx, b.tenant, inv.InvoiceID, cancelled)
	b.wants("a cancelled one", err, dom.ErrNotFound)
}

// Every issued bill is asked about until its email has left, for a week.
func TestDBBillsAreEmailed(t *testing.T) {
	b := newBench(t, true)
	box := &mailbox{answer: dom.BillEmail{MessageID: uuid.NewString(), Status: "NOT_SENT", Reason: "NO_APPROVED_WORDING"}}
	b.Emails = box
	first, second := uuid.NewString(), uuid.NewString()
	product := b.product(2000)
	b.plan(product, first, uuid.NewString())
	b.plan(product, second, uuid.NewString())
	b.bill(2)
	b.now = time.Now().UTC() // bills are stamped with the real time they are issued
	send := func(want int, moving bool) {
		t.Helper()
		box.asked = nil
		got, err := b.EmailBills(b.ctx, b.tenant, b.brand)
		if !errors.Is(err, box.err) || got != moving || len(box.asked) != want {
			t.Fatalf("asked %d, moving %v, %v", len(box.asked), got, err)
		}
	}
	status := func(want string) {
		t.Helper()
		runs, err := b.Runs(b.ctx, b.tenant, b.brand)
		b.must(err)
		run, err := b.Run(b.ctx, b.tenant, runs[0].ID)
		b.must(err)
		for _, it := range run.Items {
			if it.EmailStatus+" "+it.EmailReason != want {
				t.Fatalf("%q %q, want %q", it.EmailStatus, it.EmailReason, want)
			}
		}
	}
	send(1, false) // no wording: asking for the second is pointless
	box.answer.Reason = "NO_VERIFIED_EMAIL"
	send(2, false)
	status("NOT_SENT NO_VERIFIED_EMAIL")
	box.err = dom.ErrConflict // about one bill only
	send(2, false)
	box.err = dom.ErrEmailUnavailable
	send(1, false)
	box.err, box.answer.Status, box.answer.Reason = nil, "QUEUED", ""
	send(2, true)
	send(2, false)
	now := time.Now().UTC()
	box.answer.Status, box.answer.AcceptedAt = dom.EmailAccepted, &now
	b.now = now.Add(dom.EmailPeriod + time.Hour)
	send(0, false) // too old to go by itself
	_, err := b.EmailBill(b.ctx, b.tenant, b.bill1(first, 2).InvoiceID, "")
	b.wants("nobody asks", err, dom.ErrIdentityRequired)
	_, err = b.EmailBill(b.ctx, uuid.NewString(), b.bill1(first, 2).InvoiceID, "agent")
	b.wants("another tenant", err, dom.ErrNotFound)
	_, err = b.EmailBill(b.ctx, b.tenant, b.bill1(first, 2).InvoiceID, "agent")
	b.must(err)
	b.now = now
	send(1, false) // the other one
	send(0, false)
	status("ACCEPTED ")
}

func TestDBOnlyAnIssuedBillIsAttached(t *testing.T) {
	b := newBench(t, false)
	account := uuid.NewString()
	b.plan(b.product(2000), account, uuid.NewString())
	b.bill(2)
	b.Emails = &mailbox{}
	inv := b.bill1(account, 2)
	_, _, err := b.IssuedBillPDF(b.ctx, b.tenant, inv.InvoiceID)
	b.wants("a draft's PDF", err, dom.ErrNotFound)
	_, err = b.EmailBill(b.ctx, b.tenant, inv.InvoiceID, "agent")
	b.wants("email a draft", err, dom.ErrConflict)
	runs, err := b.Runs(b.ctx, b.tenant, b.brand)
	b.must(err)
	_, err = b.ApproveRun(b.ctx, b.tenant, runs[0].ID, "boss")
	b.must(err)
	b.bill(2)
	pdf, _, err := b.IssuedBillPDF(b.ctx, b.tenant, inv.InvoiceID)
	if b.must(err); !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		t.Fatal("no PDF")
	}

	// Whose bill it is, for the customer search.
	for tenant, want := range map[string]int{b.tenant: 1, uuid.NewString(): 0} {
		got, err := b.BillHolders(b.ctx, tenant, " "+strings.ToLower(inv.InvoiceNumber))
		if err != nil || len(got) != want || (want == 1 && got[0] != inv.CustomerID) {
			t.Errorf("holders %v, %v", got, err)
		}
	}
	_, err = b.BillHolders(b.ctx, b.tenant, " ")
	b.wants("no number", err, dom.ErrInvalid)

	// What the customer page shows.
	bills, plans, err := b.CustomerRecord(b.ctx, b.tenant, inv.CustomerID)
	if b.must(err); len(bills) != 1 || len(plans) != 1 || bills[0].InvoiceNumber != inv.InvoiceNumber || bills[0].Outstanding <= 0 || bills[0].Outstanding != bills[0].Total {
		t.Errorf("record %+v, %+v", bills, plans)
	}
	bills, plans, err = b.CustomerRecord(b.ctx, uuid.NewString(), inv.CustomerID)
	if b.must(err); len(bills)+len(plans) != 0 {
		t.Error("another tenant sees the customer's bills")
	}
}

func TestDBNotePDF(t *testing.T) {
	b := newBench(t, true)
	account := uuid.NewString()
	b.plan(b.product(2000), account, uuid.NewString())
	b.bill(2)
	inv := b.bill1(account, 2)
	var id string
	b.must(b.Tx.WithinTransaction(b.ctx, func(ctx context.Context) (err error) {
		id, err = b.credit(ctx, inv, "CN-1", "REFUND_OTHER", "staff words \u8a08", "ev", 500, true)
		return err
	}))
	first, number, err := b.NotePDF(b.ctx, b.tenant, inv.InvoiceID, billing.Credit, id)
	b.must(err)
	if number != "CN-1" || !bytes.HasPrefix(first, []byte("%PDF-")) {
		t.Fatalf("number %q, %d bytes", number, len(first))
	}
	b.details("Second Inc.")
	b.now = b.now.AddDate(0, 0, 3)
	again, _, err := b.NotePDF(b.ctx, b.tenant, inv.InvoiceID, billing.Credit, id)
	b.must(err)
	if !bytes.Equal(first, again) {
		t.Fatal("the kept PDF changed")
	}
	if _, err := b.pool.Exec(b.ctx, `DELETE FROM billing.note_documents WHERE note_id = $1`, id); err == nil {
		t.Fatal("a kept PDF was deleted")
	}
	dn, _, err := billing.NewDebitNote(uuid.NewString(), inv, "DN-1", "UNDER_BILLED", "", 100, 9, "", "ev", "")
	b.must(err)
	b.must(b.Invoices.CreateDebitNote(b.ctx, dn))
	_, number, err = b.NotePDF(b.ctx, b.tenant, inv.InvoiceID, billing.Debit, dn.DebitNoteID)
	b.must(err)
	if number != "DN-1" {
		t.Fatalf("number %q", number)
	}
	for name, c := range map[string][3]string{"another tenant": {uuid.NewString(), billing.Credit, id}, "the wrong kind": {b.tenant, billing.Debit, id},
		"unknown": {b.tenant, billing.Credit, uuid.NewString()}} {
		_, _, err := b.NotePDF(b.ctx, c[0], inv.InvoiceID, c[1], c[2])
		b.wants(name, err, dom.ErrNotFound)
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

// The logo is kept with its version, cleaned, and the event does not carry it.
func TestDBBillLogo(t *testing.T) {
	b := newBench(t, true)
	var raw bytes.Buffer
	b.must(png.Encode(&raw, image.NewGray(image.Rect(0, 0, 30, 10))))
	d := dom.BillDetails{TenantID: b.tenant, BrandID: b.brand, BrandName: "Example Mobile", LegalName: "Example Inc.",
		Address: "1 Example Street", SupportEmail: "help@example.com", PublishedBy: "owner", Reason: "logo", Logo: raw.Bytes()}
	_, err := b.PublishBillDetails(b.ctx, d)
	b.must(err)
	list, err := b.BillDetails(b.ctx, b.tenant, b.brand)
	b.must(err)
	if _, err := png.Decode(bytes.NewReader(list[0].Logo)); err != nil {
		t.Fatalf("the kept logo: %v", err)
	}
	var payload string
	b.must(b.pool.QueryRow(b.ctx, `SELECT payload_json::text FROM billing.outbox WHERE aggregate_id = $1`, list[0].ID).Scan(&payload))
	if !strings.Contains(payload, `"logo_sha256"`) || strings.Contains(payload, base64.StdEncoding.EncodeToString(list[0].Logo)) {
		t.Fatalf("event: %s", payload)
	}
	d.Logo = []byte("not a picture")
	_, err = b.PublishBillDetails(b.ctx, d)
	b.wants("a text as logo", err, dom.ErrInvalid)
}
