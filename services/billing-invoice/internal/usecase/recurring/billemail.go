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

// Emails asks customer-account to email a bill to its customer. Asking again
// for the same bill is safe: it is sent once. ErrEmailUnavailable means that no
// bill can be asked for now; any other error is about this bill only.
type Emails interface {
	SendBill(ctx context.Context, inv *billing.Invoice) (dom.BillEmail, error)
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
	since, after := u.Now().Add(-dom.EmailPeriod), ""
	var errs []error // one bill's problem never stops the others
	for {
		due, err := u.Repo.BillsToEmail(ctx, tenantID, brandID, since, after, emailPage)
		if err != nil {
			return moving, errors.Join(append(errs, err)...)
		}
		for _, d := range due {
			after = d.InvoiceID
			e, err := u.email(ctx, tenantID, d.InvoiceID, serviceActor)
			if err != nil {
				errs = append(errs, fmt.Errorf("bill %s: %w", d.InvoiceID, err))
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

// emailAll emails every brand's bills. When some are on their way it looks again
// soon, so the console shows how they ended.
func (u *Usecase) emailAll(ctx context.Context, brands []dom.Settings, logger *slog.Logger) {
	var moving bool
	for _, s := range brands {
		m, err := u.EmailBills(ctx, s.TenantID, s.BrandID)
		moving = moving || m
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
