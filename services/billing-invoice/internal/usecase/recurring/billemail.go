package recurring

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/billing"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

// Emails asks customer-account to email a bill or a credit note to its customer.
// Asking again for the same one is safe: it is sent once. ErrEmailUnavailable
// means that nothing can be asked for now; any other error is about this one only.
type Emails interface {
	SendBill(ctx context.Context, inv *billing.Invoice) (dom.BillEmail, error)
	SendCreditNote(ctx context.Context, inv *billing.Invoice, n *billing.Note) (dom.BillEmail, error)
}

const (
	emailPage = 200
	emailLook = time.Minute
)

// EmailBills asks for the email of every bill the brand issued lately, and asks
// again about those that have not left. It reports whether any is newly on its way.
func (u *Usecase) EmailBills(ctx context.Context, tenantID, brandID string) (moving bool, err error) {
	if u.Emails == nil {
		return false, nil
	}
	return emailDue(func(after string) ([]dom.EmailDue, error) {
		return u.Repo.BillsToEmail(ctx, tenantID, brandID, u.Now().Add(-dom.EmailPeriod), after, emailPage)
	}, func(d dom.EmailDue) (string, dom.BillEmail, error) {
		e, err := u.email(ctx, tenantID, d.InvoiceID, serviceActor)
		return "bill " + d.InvoiceID, e, err
	})
}

// EmailCreditNotes does the same for the brand's credit notes. A brand without
// wording for them still gets its bills out.
func (u *Usecase) EmailCreditNotes(ctx context.Context, tenantID, brandID string) (moving bool, err error) {
	if u.Emails == nil {
		return false, nil
	}
	return emailDue(func(after string) ([]dom.EmailDue, error) {
		return u.Repo.CreditNotesToEmail(ctx, tenantID, brandID, u.Now().Add(-dom.EmailPeriod), after, emailPage)
	}, func(d dom.EmailDue) (string, dom.BillEmail, error) {
		e, err := u.emailCreditNote(ctx, tenantID, d.InvoiceID, d.NoteID)
		return "credit note " + d.NoteID, e, err
	})
}

func (u *Usecase) emailCreditNote(ctx context.Context, tenantID, invoiceID, noteID string) (dom.BillEmail, error) {
	inv, err := u.Invoices.GetInvoice(ctx, tenantID, invoiceID)
	if err != nil {
		return dom.BillEmail{}, err
	}
	if inv == nil {
		return dom.BillEmail{}, dom.ErrNotFound
	}
	n, err := u.note(ctx, tenantID, invoiceID, billing.Credit, noteID)
	if err != nil {
		return dom.BillEmail{}, err
	}
	e, err := u.Emails.SendCreditNote(ctx, inv, n)
	if err != nil {
		return e, err
	}
	return e, u.Repo.SaveCreditNoteEmail(ctx, tenantID, inv.DataResidencyRegion, noteID, serviceActor, e)
}

// emailDue goes through what list gives, page by page.
func emailDue(list func(after string) ([]dom.EmailDue, error), send func(dom.EmailDue) (what string, e dom.BillEmail, err error)) (moving bool, err error) {
	after := ""
	var errs []error // one email's problem never stops the others
	for {
		due, err := list(after)
		if err != nil {
			return moving, errors.Join(append(errs, err)...)
		}
		for _, d := range due {
			if after = d.InvoiceID; d.NoteID != "" {
				after = d.NoteID
			}
			what, e, err := send(d)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", what, err))
			}
			if errors.Is(err, dom.ErrEmailUnavailable) || e.StopsBrand() {
				return moving, errors.Join(errs...)
			}
			moving = moving || (e.Status == dom.EmailQueued && d.Status != dom.EmailQueued)
		}
		if len(due) < emailPage {
			return moving, errors.Join(errs...)
		}
	}
}

// EmailBill asks for one issued bill's email because a person wants it sent,
// however old the bill is. A bill already emailed is not sent again here.
func (u *Usecase) EmailBill(ctx context.Context, tenantID, invoiceID, actor string) (*dom.BillEmail, error) {
	if actor == "" {
		return nil, dom.ErrIdentityRequired
	}
	if u.Emails == nil {
		return nil, dom.ErrEmailUnavailable
	}
	e, err := u.email(ctx, tenantID, invoiceID, actor)
	if err != nil {
		return nil, err
	}
	return &e, nil
}

func (u *Usecase) email(ctx context.Context, tenantID, invoiceID, actor string) (dom.BillEmail, error) {
	inv, err := u.issued(ctx, tenantID, invoiceID)
	if err != nil {
		return dom.BillEmail{}, err
	}
	e, err := u.Emails.SendBill(ctx, inv)
	if err != nil {
		return e, err
	}
	return e, u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := u.Repo.SaveBillEmail(ctx, tenantID, inv.DataResidencyRegion, invoiceID, actor, e); err != nil || actor == serviceActor {
			return err
		}
		return u.emit(ctx, "Invoice", invoiceID, "billing.invoice_email.requested.v1", tenantID, inv.BrandID, map[string]any{
			"tenant_id": tenantID, "invoice_id": invoiceID, "message_id": e.MessageID, "status": e.Status, "actor": actor,
			"correlation_id": correlation(ctx), "timestamp": u.Now().UTC()})
	})
}

// IssuedBillPDF is the PDF of an issued bill, for the email that carries it.
func (u *Usecase) IssuedBillPDF(ctx context.Context, tenantID, invoiceID string) ([]byte, string, error) {
	inv, err := u.Invoices.GetInvoice(ctx, tenantID, invoiceID)
	if err != nil {
		return nil, "", err
	}
	if inv == nil || inv.Status != billing.StatusIssued {
		return nil, "", dom.ErrNotFound
	}
	return u.BillPDF(ctx, tenantID, invoiceID)
}

// IssuedCreditNotePDF is the PDF of a credit note that stands, for its email.
func (u *Usecase) IssuedCreditNotePDF(ctx context.Context, tenantID, invoiceID, noteID string) ([]byte, string, error) {
	n, err := u.note(ctx, tenantID, invoiceID, billing.Credit, noteID)
	if err != nil {
		return nil, "", err
	}
	if n.Status == billing.NoteVoided {
		return nil, "", dom.ErrNotFound
	}
	return u.NotePDF(ctx, tenantID, invoiceID, billing.Credit, noteID)
}

// emailAll emails every brand's bills and credit notes. When some are on their way it looks again
// soon, so the console shows how they ended.
func (u *Usecase) emailAll(ctx context.Context, brands []dom.Settings, logger *slog.Logger) {
	var moving bool
	for _, s := range brands {
		m, err := u.EmailBills(ctx, s.TenantID, s.BrandID)
		n, noteErr := u.EmailCreditNotes(ctx, s.TenantID, s.BrandID)
		moving, err = moving || m || n, errors.Join(err, noteErr)
		if err != nil && !errors.Is(err, context.Canceled) {
			logger.Error("bill emails: brand not finished; the next pass tries again", slog.String("tenant_id", s.TenantID),
				slog.String("brand_id", s.BrandID), slog.String("error", err.Error()))
		}
	}
	if moving {
		time.AfterFunc(emailLook, u.wake)
	}
}

// BillHolders answers whose bill it is, for the customer search.
func (u *Usecase) BillHolders(ctx context.Context, tenantID, number string) ([]string, error) {
	if number = strings.TrimSpace(number); number == "" {
		return nil, fmt.Errorf("%w: value must be a bill number", dom.ErrInvalid)
	}
	return u.Repo.BillHolders(ctx, tenantID, number)
}

// customerPage is how many bills and plans the customer page shows.
const customerPage = 50

// CustomerRecord answers a customer's latest bills and line plans.
func (u *Usecase) CustomerRecord(ctx context.Context, tenantID, customerID string) ([]dom.CustomerBill, []dom.Subscription, error) {
	bills, err := u.Repo.CustomerBills(ctx, tenantID, customerID, customerPage)
	if err != nil {
		return nil, nil, err
	}
	plans, err := u.Repo.CustomerPlans(ctx, tenantID, customerID, customerPage)
	return bills, plans, err
}
