package recurring

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/billing"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

// WriteOffSettings answers the tenant's choice; no approval mode until it makes one.
func (u *Usecase) WriteOffSettings(ctx context.Context, tenantID string) (*dom.WriteOffSettings, error) {
	s, err := u.Repo.WriteOffSettings(ctx, tenantID)
	if errors.Is(err, dom.ErrNotFound) {
		return &dom.WriteOffSettings{TenantID: tenantID}, nil
	}
	return s, err
}

// SaveWriteOffSettings is the tenant's own decision: a super admin who could make
// it would be giving themselves the tenant's permission.
func (u *Usecase) SaveWriteOffSettings(ctx context.Context, s dom.WriteOffSettings, superAdmin bool) (*dom.WriteOffSettings, error) {
	switch {
	case s.UpdatedBy == "":
		return nil, dom.ErrIdentityRequired
	case superAdmin:
		return nil, dom.ErrTenantOwnDecision
	case strings.TrimSpace(s.Reason) == "":
		return nil, dom.Invalid("reason is required")
	}
	if err := s.Validate(u.Now()); err != nil {
		return nil, err
	}
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := u.Repo.SaveWriteOffSettings(ctx, &s); err != nil {
			return err
		}
		return u.emit(ctx, "WriteOffSettings", s.TenantID, "billing.write_off_settings.saved.v1", s.TenantID, "", map[string]any{
			"tenant_id": s.TenantID, "settings": s, "correlation_id": correlation(ctx), "timestamp": u.Now().UTC()})
	})
	return &s, err
}

type confirmation struct{}

// WithConfirmation notes when the person confirmed with their second factor, for
// the evidence of a write-off.
func WithConfirmation(ctx context.Context, at time.Time) context.Context {
	return context.WithValue(ctx, confirmation{}, at.UTC())
}

// Periods tells whether a month of the tenant's books, such as 2026-06, is closed.
type Periods interface {
	Closed(ctx context.Context, tenantID, period string) (bool, error)
}

// WriteOffRequest asks for a write-off, or for undoing one. Amount 0 is all the
// bill still owes; AccountingDate "" is today.
type WriteOffRequest struct {
	TenantID, InvoiceID, Reference string
	Amount                         int64
	AccountingDate, Reason, Actor  string
	SuperAdmin                     bool
}

func (q *WriteOffRequest) check() error {
	switch {
	case q.Actor == "":
		return dom.ErrIdentityRequired
	case strings.TrimSpace(q.Reason) == "":
		return dom.Invalid("reason is required")
	case q.Amount < 0:
		return dom.Invalid("amount_minor_units cannot be negative")
	}
	return nil
}

// WriteOff takes what a bill still owes, or part of it, off the books. The
// tenant's choice decides whether it is posted at once, left for a second person,
// or refused; a super admin needs the tenant's permission.
func (u *Usecase) WriteOff(ctx context.Context, q WriteOffRequest) (*dom.WriteOff, error) {
	return u.askWriteOff(ctx, q, func(ctx context.Context, w *dom.WriteOff) error {
		owed, err := u.Repo.LockBalance(ctx, q.TenantID, q.InvoiceID)
		if err != nil {
			return err
		}
		if w.Amount == 0 {
			w.Amount = owed.Outstanding()
		}
		return writable(owed, w.Amount)
	})
}

// CorrectWriteOff undoes a posted write-off, all of it, by a linked entry under
// the same rules: the customer then owes that amount again. The first entry stays.
func (u *Usecase) CorrectWriteOff(ctx context.Context, id string, q WriteOffRequest) (*dom.WriteOff, error) {
	if err := q.check(); err != nil {
		return nil, err
	}
	wrong, err := u.writeOff(ctx, q.TenantID, id)
	if err != nil {
		return nil, err
	}
	switch {
	case wrong.Corrects != "":
		return nil, fmt.Errorf("%w: this is itself a correction; make a new write-off instead", dom.ErrConflict)
	case wrong.Status != dom.WriteOffPosted:
		return nil, fmt.Errorf("%w: this write-off is %s, so there is nothing to undo", dom.ErrConflict, strings.ToLower(wrong.Status))
	}
	q.InvoiceID, q.Amount = wrong.InvoiceID, wrong.Amount
	return u.askWriteOff(ctx, q, func(_ context.Context, w *dom.WriteOff) error {
		w.Corrects = wrong.ID
		return nil
	})
}

func (u *Usecase) writeOff(ctx context.Context, tenantID, id string) (w *dom.WriteOff, err error) {
	err = u.Tx.WithinTransaction(ctx, func(ctx context.Context) (err error) {
		w, err = u.Repo.LockWriteOff(ctx, tenantID, id)
		return err
	})
	return w, err
}

func (u *Usecase) askWriteOff(ctx context.Context, q WriteOffRequest, fill func(context.Context, *dom.WriteOff) error) (*dom.WriteOff, error) {
	if err := q.check(); err != nil {
		return nil, err
	}
	mode, err := u.writeOffMode(ctx, q.TenantID, q.SuperAdmin)
	if err != nil {
		return nil, err
	}
	inv, err := u.issued(ctx, q.TenantID, q.InvoiceID)
	if err != nil {
		return nil, err
	}
	date, err := u.accountingDate(ctx, inv, q.AccountingDate)
	if err != nil {
		return nil, err
	}
	// Another service is asked before the transaction: it may be slow.
	if err := u.periodOpen(ctx, q.TenantID, date); err != nil {
		return nil, err
	}
	w := &dom.WriteOff{TenantID: q.TenantID, BrandID: inv.BrandID, Region: inv.DataResidencyRegion, InvoiceID: q.InvoiceID,
		InvoiceNumber: inv.InvoiceNumber, Reference: q.Reference, Amount: q.Amount, CurrencyCode: inv.CurrencyCode, Reason: q.Reason,
		AccountingDate: date, ApprovalMode: mode, RequestedBy: q.Actor}
	err = u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := fill(ctx, w); err != nil {
			return err
		}
		if err := u.Repo.AddWriteOff(ctx, w); err != nil {
			return err
		}
		if mode != dom.DualControl {
			return u.post(ctx, w, q.Actor, "")
		}
		return u.emitWriteOff(ctx, w, "requested")
	})
	return w, err
}

// accountingDate is the day asked for, or today where the brand is. It cannot be
// in the future or before the bill.
func (u *Usecase) accountingDate(ctx context.Context, inv *billing.Invoice, asked string) (string, error) {
	settings, err := u.Repo.GetSettings(ctx, inv.TenantID, inv.BrandID)
	if errors.Is(err, dom.ErrNotFound) {
		settings, err = &dom.Settings{Timezone: "UTC"}, nil
	}
	if err != nil {
		return "", err
	}
	today, err := settings.Today(u.Now())
	if err != nil || asked == "" {
		return today.Format(time.DateOnly), err
	}
	day, err := time.Parse(time.DateOnly, asked)
	switch {
	case err != nil:
		return "", dom.Invalid("accounting_date must be a date such as 2026-06-30")
	case day.After(today):
		return "", dom.Invalid("accounting_date cannot be in the future")
	case asked < inv.IssueDate.Format(time.DateOnly):
		return "", dom.Invalid("accounting_date cannot be before the bill, %s", inv.IssueDate.Format(time.DateOnly))
	}
	return asked, nil
}

// periodOpen refuses an entry in a month the tenant has closed. When that cannot
// be checked, the answer is no.
func (u *Usecase) periodOpen(ctx context.Context, tenantID, date string) error {
	month := date[:len("2006-01")]
	if u.Periods == nil {
		return fmt.Errorf("%w: whether %s is closed; the ledger connection is not set up", dom.ErrUnchecked, month)
	}
	closed, err := u.Periods.Closed(ctx, tenantID, month)
	if err != nil {
		return fmt.Errorf("%w: whether %s is closed (%v)", dom.ErrUnchecked, month, err)
	}
	if closed {
		return fmt.Errorf("%w: %s; use a date in an open month", dom.ErrPeriodClosed, month)
	}
	return nil
}

func (u *Usecase) writeOffMode(ctx context.Context, tenantID string, superAdmin bool) (string, error) {
	s, err := u.WriteOffSettings(ctx, tenantID)
	if err != nil {
		return "", err
	}
	return s.ModeFor(superAdmin, u.Now())
}

// DecideWriteOff posts or rejects a waiting write-off. It keeps the rule it was
// asked under: the person who asked cannot approve it, even if the tenant has
// since chosen one person. A super admin needs the tenant's permission for either.
func (u *Usecase) DecideWriteOff(ctx context.Context, tenantID, id string, approve bool, note, actor string, superAdmin bool) (*dom.WriteOff, error) {
	switch {
	case actor == "":
		return nil, dom.ErrIdentityRequired
	case !approve && strings.TrimSpace(note) == "":
		return nil, dom.Invalid("note is required: say why it is rejected")
	}
	if approve { // the month may have been closed while it waited
		seen, err := u.writeOff(ctx, tenantID, id)
		if err != nil {
			return nil, err
		}
		if seen.Status == dom.WriteOffPending {
			if err := u.periodOpen(ctx, tenantID, seen.AccountingDate); err != nil {
				return nil, err
			}
		}
	}
	var w *dom.WriteOff
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		var err error
		if w, err = u.Repo.LockWriteOff(ctx, tenantID, id); err != nil {
			return err
		}
		if w.Status != dom.WriteOffPending {
			return fmt.Errorf("%w: this write-off is already %s", dom.ErrConflict, strings.ToLower(w.Status))
		}
		if superAdmin {
			if _, err := u.writeOffMode(ctx, tenantID, true); err != nil {
				return err
			}
		}
		if approve {
			if !superAdmin && strings.EqualFold(w.RequestedBy, actor) {
				return dom.ErrSelfApproval
			}
			return u.post(ctx, w, actor, note)
		}
		now := u.Now().UTC()
		w.Status, w.DecidedBy, w.DecidedAt, w.DecisionNote = dom.WriteOffRejected, actor, &now, note
		if err := u.Repo.DecideWriteOff(ctx, w); err != nil {
			return err
		}
		return u.emitWriteOff(ctx, w, "rejected")
	})
	return w, err
}

func (u *Usecase) WriteOffs(ctx context.Context, tenantID string, f dom.WriteOffFilter) ([]dom.WriteOff, error) {
	if err := f.Validate(); err != nil {
		return nil, err
	}
	return u.Repo.ListWriteOffs(ctx, tenantID, f)
}

// post takes the amount off the bill, inside the caller's transaction. The
// balance is checked again: the customer may have paid since it was asked.
func (u *Usecase) post(ctx context.Context, w *dom.WriteOff, approver, note string) error {
	owed, err := u.Repo.LockBalance(ctx, w.TenantID, w.InvoiceID)
	if err != nil {
		return err
	}
	kind, action := dom.ReceiptWriteOff, "write_off"
	if w.Corrects != "" {
		kind, action = dom.ReceiptWriteOffReversal, "write_off_corrected"
	} else if err := writable(owed, w.Amount); err != nil {
		return err
	}
	inv, err := u.issued(ctx, w.TenantID, w.InvoiceID)
	if err != nil {
		return err
	}
	if w.EvidenceID, err = u.record(ctx, inv, action, map[string]any{"write_off_id": w.ID, "corrects_write_off_id": w.Corrects, "accounting_date": w.AccountingDate, "amount_minor_units": w.Amount,
		"reason": w.Reason, "approval_mode": w.ApprovalMode, "requested_by": w.RequestedBy, "approved_by": approver, "approver_confirmed_at": ctx.Value(confirmation{})}); err != nil {
		return err
	}
	now := u.Now().UTC()
	w.Status, w.DecidedBy, w.DecidedAt, w.DecisionNote = dom.WriteOffPosted, approver, &now, note
	if err := u.Repo.DecideWriteOff(ctx, w); err != nil {
		return err
	}
	if err := u.emitWriteOff(ctx, w, "posted"); err != nil {
		return err
	}
	return u.receive(ctx, &dom.Receipt{TenantID: w.TenantID, InvoiceID: w.InvoiceID, Kind: kind, Reference: w.ID,
		AmountMinorUnits: w.Amount, CurrencyCode: w.CurrencyCode, Reason: w.Reason, EvidenceID: w.EvidenceID, CreatedBy: approver, OccurredAt: now})
}

func writable(owed dom.Balance, amount int64) error {
	if owed.Outstanding() <= 0 || amount > owed.Outstanding() {
		return fmt.Errorf("%w: the invoice owes %d minor units", dom.ErrConflict, max(owed.Outstanding(), 0))
	}
	return nil
}

// BillBalance answers what an issued bill still owes. The answer can change right
// after: every write-off and refund checks again under a lock.
func (u *Usecase) BillBalance(ctx context.Context, tenantID, invoiceID string) (*dom.BillBalance, error) {
	inv, err := u.issued(ctx, tenantID, invoiceID)
	if err != nil {
		return nil, err
	}
	b, err := u.Repo.Balance(ctx, tenantID, invoiceID)
	if err != nil {
		return nil, err
	}
	out := &dom.BillBalance{InvoiceID: inv.InvoiceID, InvoiceNumber: inv.InvoiceNumber, BrandID: inv.BrandID, CurrencyCode: inv.CurrencyCode,
		Due: b.Due, Settled: b.Settled, WrittenOff: b.WrittenOff, Owed: b.Outstanding(), PaymentStatus: b.Status()}
	if u.Disputes != nil {
		if open, err := u.Disputes.Open(ctx, tenantID, invoiceID); err == nil {
			out.Disputed = &open
		}
	}
	return out, nil
}

func (u *Usecase) issued(ctx context.Context, tenantID, invoiceID string) (*billing.Invoice, error) {
	inv, err := u.Invoices.GetInvoice(ctx, tenantID, invoiceID)
	switch {
	case err != nil:
		return nil, err
	case inv == nil:
		return nil, dom.ErrNotFound
	case inv.Status != billing.StatusIssued:
		return nil, fmt.Errorf("%w: the invoice is %s, not ISSUED", dom.ErrConflict, inv.Status)
	}
	return inv, nil
}

func (u *Usecase) emitWriteOff(ctx context.Context, w *dom.WriteOff, what string) error {
	return u.emit(ctx, "WriteOff", w.ID, "billing.write_off."+what+".v1", w.TenantID, w.BrandID, map[string]any{
		"tenant_id": w.TenantID, "write_off": w, "correlation_id": correlation(ctx), "timestamp": u.Now().UTC()})
}
