package recurring

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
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
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := u.Repo.AddBillDetails(ctx, &d); err != nil {
			return err
		}
		return u.emit(ctx, "BillDetails", d.ID, "billing.bill_details.published.v1", d.TenantID, d.BrandID, map[string]any{
			"tenant_id": d.TenantID, "bill_details": d, "correlation_id": correlation(ctx), "timestamp": u.Now().UTC()})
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
	pdf, err := billpdf.Render(bill)
	if err != nil {
		return nil, "", fmt.Errorf("%w: %v", dom.ErrConflict, err)
	}
	if !issued {
		return pdf, inv.InvoiceNumber, nil
	}
	sum := sha256.Sum256(pdf)
	err = u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		kept, err := u.Repo.KeepBillPDF(ctx, tenantID, inv.DataResidencyRegion, invoiceID, from.ID, hex.EncodeToString(sum[:]), pdf)
		if err != nil {
			return err
		}
		if !kept { // someone else opened it first: theirs is the one
			pdf, err = u.Repo.BillPDF(ctx, tenantID, invoiceID)
			return err
		}
		return u.emit(ctx, "Invoice", invoiceID, "billing.invoice_document.created.v1", tenantID, inv.BrandID, map[string]any{
			"tenant_id": tenantID, "invoice_id": invoiceID, "invoice_number": inv.InvoiceNumber, "details_id": from.ID,
			"sha256": hex.EncodeToString(sum[:]), "correlation_id": correlation(ctx), "timestamp": u.Now().UTC()})
	})
	return pdf, inv.InvoiceNumber, err
}

func (u *Usecase) printable(ctx context.Context, inv *billing.Invoice, from *dom.BillDetails) (*billpdf.Bill, error) {
	b := &billpdf.Bill{BrandName: from.BrandName, LegalName: from.LegalName, Address: from.Address, SupportPhone: from.SupportPhone,
		SupportEmail: from.SupportEmail, Website: from.Website, Note: from.Note, Number: inv.InvoiceNumber, Account: inv.AccountID,
		Language: inv.InvoiceLanguageCode, Currency: inv.CurrencyCode, Jurisdiction: inv.JurisdictionCode, IssueDate: inv.IssueDate,
		DueDate: inv.DueDate, Made: u.Now(), Subtotal: inv.SubtotalMinorUnits, TaxTotal: inv.TaxAmountMinorUnits, Total: inv.TotalMinorUnits}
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
