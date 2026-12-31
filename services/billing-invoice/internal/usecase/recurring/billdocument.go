package recurring

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/zoiko/zoikonex/services/billing-invoice/internal/billpdf"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/billing"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

// BillDetails lists who a brand's bills came from, newest first.
func (u *Usecase) BillDetails(ctx context.Context, tenantID, brandID string) ([]dom.BillDetails, error) {
	return u.Repo.BillDetails(ctx, tenantID, brandID)
}

// RequireBillDetails refuses a brand that has not said who its bills come from.
// No bill is issued without it.
func (u *Usecase) RequireBillDetails(ctx context.Context, tenantID, brandID string) error {
	if brandID == "" {
		return dom.ErrNoBillDetails
	}
	versions, err := u.Repo.BillDetails(ctx, tenantID, brandID)
	if err == nil && len(versions) == 0 {
		err = dom.ErrNoBillDetails
	}
	return err
}

// PublishBillDetails changes who a brand's bills come from, for bills issued
// from now on. It is the tenant's own statement; nobody checks it for them.
func (u *Usecase) PublishBillDetails(ctx context.Context, d dom.BillDetails) (*dom.BillDetails, error) {
	if d.PublishedBy == "" {
		return nil, dom.ErrIdentityRequired
	}
	if err := d.Validate(); err != nil {
		return nil, err
	}
	if err := billpdf.CheckText(d.BrandName, d.LegalName, d.Address, d.SupportPhone, d.SupportEmail, d.Website, d.Note); err != nil {
		return nil, dom.Invalid("%v", err)
	}
	if len(d.Logo) > 0 {
		logo, err := billpdf.CleanLogo(d.Logo)
		if err != nil {
			return nil, dom.Invalid("%v", err)
		}
		d.Logo = logo
	}
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := u.Repo.AddBillDetails(ctx, &d); err != nil {
			return err
		}
		// The event names the logo by its hash; the picture stays here.
		told, logo := d, ""
		if told.Logo = nil; len(d.Logo) > 0 {
			sum := sha256.Sum256(d.Logo)
			logo = hex.EncodeToString(sum[:])
		}
		return u.emit(ctx, "BillDetails", d.ID, "billing.bill_details.published.v1", d.TenantID, d.BrandID, map[string]any{
			"tenant_id": d.TenantID, "bill_details": told, "logo_sha256": logo, "correlation_id": correlation(ctx), "timestamp": u.Now().UTC()})
	})
	return &d, err
}

// BillPDF is the bill as a PDF, with its number. An issued bill's is made once
// and kept: the same file is given ever after. Any other bill's is a marked copy
// that is not kept.
func (u *Usecase) BillPDF(ctx context.Context, tenantID, invoiceID string) ([]byte, string, error) {
	inv, err := u.Invoices.GetInvoice(ctx, tenantID, invoiceID)
	if err != nil {
		return nil, "", err
	}
	if inv == nil {
		return nil, "", dom.ErrNotFound
	}
	issued := inv.Status == billing.StatusIssued
	if issued {
		if pdf, err := u.Repo.BillPDF(ctx, tenantID, invoiceID); err != nil || pdf != nil {
			return pdf, inv.InvoiceNumber, err
		}
	}
	versions, err := u.Repo.BillDetails(ctx, tenantID, inv.BrandID)
	if err != nil {
		return nil, "", err
	}
	from := dom.DetailsFor(versions, inv.IssuedAt)
	if from == nil {
		return nil, "", dom.ErrNoBillDetails
	}
	bill, err := u.printable(ctx, inv, from)
	if err != nil {
		return nil, "", err
	}
	pdf, sum, err := render(bill)
	if err != nil || !issued {
		return pdf, inv.InvoiceNumber, err
	}
	pdf, err = u.keep(ctx, inv, "billing.invoice_document.created.v1", map[string]any{"details_id": from.ID, "sha256": sum}, pdf,
		func(ctx context.Context) (bool, error) {
			return u.Repo.KeepBillPDF(ctx, tenantID, inv.DataResidencyRegion, invoiceID, from.ID, sum, pdf)
		}, func(ctx context.Context) ([]byte, error) { return u.Repo.BillPDF(ctx, tenantID, invoiceID) })
	return pdf, inv.InvoiceNumber, err
}

func render(b *billpdf.Bill) (pdf []byte, sum string, err error) {
	if pdf, err = billpdf.Render(b); err != nil {
		return nil, "", fmt.Errorf("%w: %v", dom.ErrConflict, err)
	}
	h := sha256.Sum256(pdf)
	return pdf, hex.EncodeToString(h[:]), nil
}

// keep stores a new document and tells of it. When someone else opened it first,
// theirs is the one.
func (u *Usecase) keep(ctx context.Context, inv *billing.Invoice, event string, facts map[string]any, pdf []byte,
	store func(context.Context) (bool, error), kept func(context.Context) ([]byte, error)) ([]byte, error) {
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		first, err := store(ctx)
		if err != nil {
			return err
		}
		if !first {
			pdf, err = kept(ctx)
			return err
		}
		facts["tenant_id"], facts["invoice_id"], facts["invoice_number"] = inv.TenantID, inv.InvoiceID, inv.InvoiceNumber
		facts["correlation_id"], facts["timestamp"] = correlation(ctx), u.Now().UTC()
		return u.emit(ctx, "Invoice", inv.InvoiceID, event, inv.TenantID, inv.BrandID, facts)
	})
	return pdf, err
}

// NotePDF is a credit or debit note as a PDF, with its number. It is made once
// and kept, with the bill details in force when the note was issued.
func (u *Usecase) NotePDF(ctx context.Context, tenantID, invoiceID, kind, noteID string) ([]byte, string, error) {
	inv, err := u.Invoices.GetInvoice(ctx, tenantID, invoiceID)
	if err != nil {
		return nil, "", err
	}
	if inv == nil {
		return nil, "", dom.ErrNotFound
	}
	n, err := u.note(ctx, tenantID, invoiceID, kind, noteID)
	if err != nil {
		return nil, "", err
	}
	void := n.Status == billing.NoteVoided
	if !void {
		if pdf, err := u.Repo.NotePDF(ctx, tenantID, n.ID); err != nil || pdf != nil {
			return pdf, n.Number, err
		}
	}
	versions, err := u.Repo.BillDetails(ctx, tenantID, inv.BrandID)
	if err != nil {
		return nil, "", err
	}
	from := dom.DetailsFor(versions, &n.IssuedAt)
	if from == nil {
		return nil, "", dom.ErrNoBillDetails
	}
	b := blank(inv, from, u.Now())
	b.Number, b.IssueDate, b.Subtotal, b.TaxTotal, b.Total = n.Number, &n.IssuedAt, n.Amount, n.Tax, n.Total
	b.Corrects = &billpdf.Corrected{Title: "Credit note", Total: "Amount credited", BillNumber: inv.InvoiceNumber, BillDate: inv.IssueDate}
	if n.Kind == billing.Debit {
		b.Corrects.Title, b.Corrects.Total = "Debit note", "Added to the bill"
	}
	b.Lines = []billpdf.Line{{Description: n.PrintedReason(), Amount: n.Amount, Tax: n.Tax}}
	if void {
		b.Mark = "CANCELLED"
	}
	pdf, sum, err := render(b)
	if err != nil || void {
		return pdf, n.Number, err
	}
	pdf, err = u.keep(ctx, inv, "billing.note_document.created.v1", map[string]any{"note_id": n.ID, "note_kind": n.Kind, "note_number": n.Number,
		"details_id": from.ID, "sha256": sum}, pdf,
		func(ctx context.Context) (bool, error) { return u.Repo.KeepNotePDF(ctx, inv, *n, from.ID, sum, pdf) },
		func(ctx context.Context) ([]byte, error) { return u.Repo.NotePDF(ctx, tenantID, n.ID) })
	return pdf, n.Number, err
}

func (u *Usecase) note(ctx context.Context, tenantID, invoiceID, kind, noteID string) (*billing.Note, error) {
	var notes []billing.Note
	if kind == billing.Credit {
		list, err := u.Invoices.ListCreditNotesByInvoice(ctx, tenantID, invoiceID)
		if err != nil {
			return nil, err
		}
		for _, n := range list {
			notes = append(notes, n.Note())
		}
	} else {
		list, err := u.Invoices.ListDebitNotesByInvoice(ctx, tenantID, invoiceID)
		if err != nil {
			return nil, err
		}
		for _, n := range list {
			notes = append(notes, n.Note())
		}
	}
	for i := range notes {
		if strings.EqualFold(notes[i].ID, noteID) {
			return &notes[i], nil
		}
	}
	return nil, dom.ErrNotFound
}

// blank is a document from the brand about the bill's account, with no amounts.
func blank(inv *billing.Invoice, from *dom.BillDetails, made time.Time) *billpdf.Bill {
	return &billpdf.Bill{BrandName: from.BrandName, LegalName: from.LegalName, Address: from.Address, SupportPhone: from.SupportPhone,
		SupportEmail: from.SupportEmail, Website: from.Website, Note: from.Note, Logo: from.Logo, Account: inv.AccountID, Language: inv.InvoiceLanguageCode,
		Currency: inv.CurrencyCode, Jurisdiction: inv.JurisdictionCode, Made: made}
}

func (u *Usecase) printable(ctx context.Context, inv *billing.Invoice, from *dom.BillDetails) (*billpdf.Bill, error) {
	b := blank(inv, from, u.Now())
	b.Number, b.IssueDate, b.DueDate = inv.InvoiceNumber, inv.IssueDate, inv.DueDate
	b.Subtotal, b.TaxTotal, b.Total = inv.SubtotalMinorUnits, inv.TaxAmountMinorUnits, inv.TotalMinorUnits
	switch inv.Status {
	case billing.StatusIssued:
	case billing.StatusCancelled:
		b.Mark = "CANCELLED"
	default:
		b.Mark = "DRAFT, NOT A BILL"
	}
	items, err := u.Invoices.GetInvoiceLineItems(ctx, inv.InvoiceID)
	if err != nil {
		return nil, err
	}
	phones := map[string]string{}
	for _, it := range items {
		l := billpdf.Line{Description: it.LineDescription, Amount: it.LineAmountMinorUnits, Tax: it.TaxAmountMinorUnits, Taxes: it.TaxBreakdown}
		if it.SubscriptionID != "" {
			phone, ok := phones[it.SubscriptionID]
			if !ok {
				s, err := u.Repo.GetSubscription(ctx, inv.TenantID, it.SubscriptionID)
				if err != nil {
					return nil, err
				}
				phone = s.LineReference
				phones[it.SubscriptionID] = phone
			}
			l.Detail = phone
		}
		if it.PeriodStart != nil && it.PeriodEnd != nil {
			if l.Detail != "" {
				l.Detail += ", "
			}
			l.Detail += span(*it.PeriodStart, *it.PeriodEnd)
		}
		b.Lines = append(b.Lines, l)
	}
	return b, nil
}

func span(from, to time.Time) string {
	const layout = "January 2, 2006"
	return from.Format(layout) + " to " + to.Format(layout)
}
