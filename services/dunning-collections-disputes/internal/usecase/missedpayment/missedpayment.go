// Package missedpayment runs each brand's missed-payment schedule and records
// the carrier steps a person takes.
package missedpayment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"
	dom "zoikonex/dunning-collections-disputes/internal/domain/missedpayment"
	"zoikonex/dunning-collections-disputes/internal/domain/outbox"
	pg "zoikonex/dunning-collections-disputes/internal/repository/postgres"
)

const source = "dunning-collections-disputes"

// noCharge is recorded on every retry until payments can charge a saved card
// (Stripe is not connected). A retry is never shown as made when it was not.
const noCharge = "No charge was made: card payments are not connected yet."

// Bills reads what is unpaid from billing, always complete: an error, never a
// part of the list. invoiceID narrows it to one bill.
type Bills interface {
	Unpaid(ctx context.Context, tenantID, brandID, invoiceID string) ([]dom.Bill, error)
}

// Reviews reports whether another service has a reason not to touch the
// account: an open fraud case or an account lock.
type Reviews interface {
	Held(ctx context.Context, tenantID, accountID, customerID string) (bool, error)
}

// Notices asks for a message to the customer in the brand's own wording.
type Notices interface {
	Send(ctx context.Context, c *dom.Case, n dom.Notice) (dom.NoticeAnswer, error)
}

// Fees asks billing for the late fee of a bill, if the tenant has one. The caller
// has checked that nothing holds the customer.
type Fees interface {
	Late(ctx context.Context, tenantID, invoiceID string) (dom.LateFee, error)
}

type Deps struct {
	Repo     dom.Repository
	Outbox   outbox.Repository
	Tx       pg.TxManager
	Bills    Bills
	Reviews  Reviews
	Notices  Notices
	Fees     Fees
	Evidence evidenceclient.Client
	Now      func() time.Time
}

type Usecase struct{ Deps }

func New(d Deps) *Usecase {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Usecase{Deps: d}
}

// Ready reports whether this server can run the schedule: it needs billing, the
// hold checks, a way to warn the customer, the fees and the Evidence Ledger.
func (u *Usecase) Ready() bool {
	return u.Bills != nil && u.Reviews != nil && u.Notices != nil && u.Fees != nil && u.Evidence != nil
}

func (u *Usecase) emit(ctx context.Context, id, event, tenantID, brandID string, payload map[string]any) error {
	payload["tenant_id"], payload["brand_id"], payload["timestamp"] = tenantID, brandID, u.Now().UTC()
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return u.Outbox.Create(ctx, &outbox.Message{AggregateType: "MissedPayment", AggregateID: id, EventType: event,
		PayloadJSON: string(b), TenantID: tenantID, BrandID: brandID})
}

// ─── Settings ────────────────────────────────────────────────────────────────

// SaveSettings stores a brand's schedule. Switching it on starts it today.
func (u *Usecase) SaveSettings(ctx context.Context, s dom.Settings) (*dom.Settings, error) {
	if err := s.Check(); err != nil {
		return nil, err
	}
	if s.Enabled && !u.Ready() {
		return nil, dom.ErrNotConfigured
	}
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		old, err := u.Repo.GetSettings(ctx, s.TenantID, s.BrandID)
		if err != nil && !errors.Is(err, dom.ErrNotFound) {
			return err
		}
		s.StartsOn = nil
		if s.Enabled {
			if err == nil && old.Enabled {
				s.StartsOn = old.StartsOn
			} else {
				today, err := s.Date(u.Now())
				if err != nil {
					return err
				}
				s.StartsOn = &today
			}
		}
		if err := u.Repo.SaveSettings(ctx, &s); err != nil {
			return err
		}
		return u.emit(ctx, s.BrandID, "dunning.missed_payment_settings.saved.v1", s.TenantID, s.BrandID, map[string]any{
			"enabled": s.Enabled, "timezone": s.Timezone, "warn_day": s.WarnDay, "retry_days": s.RetryDays, "suspend_day": s.SuspendDay,
			"cancel_day": s.CancelDay, "approved_by": s.ApprovedBy, "reason": s.Reason, "version": s.Version})
	})
	return &s, err
}

func (u *Usecase) Settings(ctx context.Context, tenantID, brandID string) (*dom.Settings, error) {
	return u.Repo.GetSettings(ctx, tenantID, brandID)
}

func (u *Usecase) List(ctx context.Context, tenantID, brandID, status string, limit, offset int) ([]dom.Case, error) {
	return u.Repo.List(ctx, tenantID, brandID, status, limit, offset)
}

// ─── The schedule ────────────────────────────────────────────────────────────

// Start works every switched-on brand now and then every interval until ctx ends.
func (u *Usecase) Start(ctx context.Context, every time.Duration, logger *slog.Logger) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		u.Pass(ctx, logger)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (u *Usecase) Pass(ctx context.Context, logger *slog.Logger) {
	brands, err := u.Repo.WorkingSettings(ctx, u.Now().Add(-dom.NoticePeriod))
	if err != nil {
		logger.Error("missed payments: the brands could not be read", slog.String("error", err.Error()))
		return
	}
	for _, s := range brands {
		if err := u.WorkBrand(ctx, s); err != nil && ctx.Err() == nil {
			logger.Error("missed payments: a brand was not fully worked; the next pass tries again",
				slog.String("alert", "MISSED_PAYMENTS_NOT_WORKED"), slog.String("tenant_id", s.TenantID),
				slog.String("brand_id", s.BrandID), slog.String("error", err.Error()))
		}
	}
}

// WorkBrand opens a case for each new unpaid bill, closes the paid ones, and
// puts what has fallen due on the work list. One bill's problem never stops the
// others. A brand that is switched off gets no new case, suspension or
// cancellation; a customer who pays is still restored.
func (u *Usecase) WorkBrand(ctx context.Context, s dom.Settings) error {
	today, err := s.Date(u.Now())
	if err != nil {
		return err
	}
	// Without the full list a paid bill and a missing one look the same, so
	// nothing is done.
	bills, err := u.Bills.Unpaid(ctx, s.TenantID, s.BrandID, "")
	if err != nil {
		return fmt.Errorf("unpaid bills: %w", err)
	}
	unpaid, owing := map[string]dom.Bill{}, map[string]bool{}
	var errs []error
	for _, b := range bills {
		unpaid[b.InvoiceID], owing[b.AccountID] = b, true
		if s.Enabled && b.Running() {
			errs = append(errs, u.open(ctx, s, b))
		}
	}
	live, err := u.Repo.Live(ctx, s.TenantID, s.BrandID)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	for i := range live {
		b, still := unpaid[live[i].InvoiceID]
		if still {
			err = u.workUnpaid(ctx, s, live[i], b, today)
		} else {
			err = u.workPaid(ctx, live[i], owing[live[i].AccountID], today)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("bill %s: %w", live[i].InvoiceNumber, err))
		}
	}
	return errors.Join(append(errs, u.tell(ctx, s))...)
}

func (u *Usecase) open(ctx context.Context, s dom.Settings, b dom.Bill) error {
	c, err := dom.NewCase(s, b)
	if err != nil {
		return err
	}
	return u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		added, err := u.Repo.AddCase(ctx, c)
		if err != nil || !added {
			return err
		}
		return u.emit(ctx, c.ID, "dunning.missed_payment.opened.v1", c.TenantID, c.BrandID, facts(c))
	})
}

func facts(c *dom.Case) map[string]any {
	return map[string]any{"missed_payment_id": c.ID, "invoice_id": c.InvoiceID, "invoice_number": c.InvoiceNumber,
		"account_id": c.AccountID, "customer_id": c.CustomerID, "outstanding_minor_units": c.Outstanding,
		"currency_code": c.CurrencyCode, "plans": c.Plans, "status": c.Status}
}

func (u *Usecase) workUnpaid(ctx context.Context, s dom.Settings, seen dom.Case, b dom.Bill, today time.Time) error {
	seen.CountFrom(s.StartsOn)
	seen.Outstanding = b.Outstanding
	// Other services are asked before the transaction: they may be slow.
	hold := ""
	if !today.Before(seen.DayZero.AddDate(0, 0, seen.WarnDay)) {
		hold = u.hold(ctx, &seen)
	}
	var warned *dom.Warning
	var warnErr error
	if hold == "" && s.Enabled && b.Running() && !b.AlreadySuspended() && seen.WarnDue(today) {
		warned, warnErr = u.warn(ctx, s, &seen, today)
	}
	var fee *dom.LateFee
	var feeErr error
	if hold == "" && s.Enabled && b.Running() && seen.LateFeeDue(today) {
		fee, feeErr = u.lateFee(ctx, &seen, today)
	}
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		c, err := u.Repo.Lock(ctx, seen.TenantID, seen.ID)
		if err != nil {
			return err
		}
		if c.Status != dom.Open && c.Status != dom.Suspended {
			return nil
		}
		if fee != nil && c.LateFee.ID == "" {
			c.LateFee = *fee
		}
		c.Outstanding, c.Hold, c.Plans = b.Outstanding, hold, b.Plans
		switch {
		case c.Busy():
			// A person is at the carrier; what they record decides what is next.
			return u.Repo.SaveCase(ctx, c)
		case !b.Running():
			return u.close(ctx, c, "every plan on the bill is cancelled")
		case !s.Enabled:
			if err := u.drop(ctx, c, "the brand's schedule is switched off"); err != nil {
				return err
			}
			return u.Repo.SaveCase(ctx, c)
		}
		c.CountFrom(s.StartsOn)
		if c.Status == dom.Open && b.AlreadySuspended() {
			c.Status, c.SuspendedOn = dom.Suspended, &today
			if err := u.drop(ctx, c, "an earlier missed bill already suspended the line"); err != nil {
				return err
			}
		}
		if c.PaidAt != nil {
			// It was paid and is owed again: no restore for now.
			c.PaidAt = nil
			if err := u.drop(ctx, c, "the bill is unpaid again"); err != nil {
				return err
			}
		}
		if c.Status == dom.Open {
			switch {
			case hold == dom.HoldDispute || hold == dom.HoldReview:
				// The date the customer was given passes while it is on hold.
				c.ForgetWarning()
				if err := u.drop(ctx, c, "on hold: the customer is warned again first"); err != nil {
					return err
				}
			case warned != nil && c.Warning.On == nil && c.Warning.Round == warned.Round:
				c.Warning = *warned
			}
		}
		for _, step := range c.Due(today) {
			switch {
			case step.Kind == dom.Retry:
				step.Status, step.Note = dom.NotMade, noCharge
			case hold != "":
				continue
			}
			if err := u.Repo.PutStep(ctx, step); err != nil {
				return err
			}
		}
		return u.Repo.SaveCase(ctx, c)
	})
	return errors.Join(err, warnErr, feeErr)
}

// lateFee asks billing. A bill it could not ask about is asked again next pass;
// billing charges a bill once, however often it is asked.
func (u *Usecase) lateFee(ctx context.Context, c *dom.Case, today time.Time) (*dom.LateFee, error) {
	f, err := u.Fees.Late(ctx, c.TenantID, c.InvoiceID)
	if err != nil {
		return nil, fmt.Errorf("billing could not be asked about a late fee: %w", err)
	}
	f.AskedOn = &today
	return &f, nil
}

// ─── Telling the customer ────────────────────────────────────────────────────

// warn asks for the warning, or how the one asked for earlier stands. The
// customer counts as warned once the mail server took it.
func (u *Usecase) warn(ctx context.Context, s dom.Settings, c *dom.Case, today time.Time) (*dom.Warning, error) {
	w := c.Warning
	a, err := u.Notices.Send(ctx, c, c.WarningNotice(today))
	if err != nil {
		if w.MessageID == "" {
			w.Status, w.Reason = dom.NoticeUnasked, dom.NoAnswer
		}
		return &w, fmt.Errorf("the customer could not be warned: %w", err)
	}
	w.MessageID, w.Status, w.Reason = a.MessageID, a.Status, a.Reason
	if a.Status == dom.NoticeAccepted && a.AcceptedAt != nil {
		on, err := s.Date(*a.AcceptedAt)
		if err != nil {
			return nil, err
		}
		w.On = &on
	}
	return &w, nil
}

// tell sends the message for each step finished lately.
func (u *Usecase) tell(ctx context.Context, s dom.Settings) error {
	steps, err := u.Repo.Untold(ctx, s.TenantID, s.BrandID, u.Now().Add(-dom.NoticePeriod))
	if err != nil {
		return err
	}
	var errs []error
	for i := range steps {
		if err := u.tellStep(ctx, &steps[i]); err != nil {
			errs = append(errs, fmt.Errorf("step %s: the customer could not be told: %w", steps[i].ID, err))
		}
	}
	return errors.Join(errs...)
}

func (u *Usecase) tellStep(ctx context.Context, s *dom.Step) error {
	var c *dom.Case
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) (err error) {
		c, err = u.Repo.Lock(ctx, s.TenantID, s.CaseID)
		return err
	})
	if err != nil {
		return err
	}
	a, err := u.Notices.Send(ctx, c, c.StepNotice(s))
	if err != nil {
		return err
	}
	s.NoticeMessageID, s.NoticeStatus, s.NoticeReason = a.MessageID, a.Status, a.Reason
	return u.Repo.SaveStep(ctx, s)
}

// RecordWarning keeps that a person warned the customer another way, such as by
// phone, when no email can reach them. The customer still gets the full time.
func (u *Usecase) RecordWarning(ctx context.Context, tenantID, id, how, actor string) (*dom.Case, error) {
	if how = strings.TrimSpace(how); how == "" || actor == "" {
		return nil, dom.Invalid("how the customer was warned is required")
	}
	if u.Evidence == nil {
		return nil, dom.ErrNotConfigured
	}
	var out *dom.Case
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		c, err := u.Repo.Lock(ctx, tenantID, id)
		if err != nil {
			return err
		}
		s, err := u.Repo.GetSettings(ctx, tenantID, c.BrandID)
		if err != nil {
			return err
		}
		today, err := s.Date(u.Now())
		if err != nil {
			return err
		}
		if !c.WarnDue(today) {
			return fmt.Errorf("%w: this bill needs no warning now", dom.ErrConflict)
		}
		if c.Hold != "" {
			return fmt.Errorf("%w: warn the customer once the hold is over", dom.ErrHeld)
		}
		c.Warning.On, c.Warning.By, c.Warning.How = &today, actor, how
		if _, err := u.evidence(ctx, c, map[string]any{"action": "warned", "how": how, "actor": actor,
			"suspend_on": c.SuspendOn(today).Format(time.DateOnly)}); err != nil {
			return err
		}
		out = c
		return u.Repo.SaveCase(ctx, c)
	})
	return out, err
}

// workPaid closes a paid bill. A suspended line first needs its restore, once
// the account owes nothing else.
func (u *Usecase) workPaid(ctx context.Context, seen dom.Case, owesMore bool, today time.Time) error {
	return u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		c, err := u.Repo.Lock(ctx, seen.TenantID, seen.ID)
		if err != nil {
			return err
		}
		if c.Status != dom.Open && c.Status != dom.Suspended {
			return nil
		}
		now := u.Now().UTC()
		if c.PaidAt == nil {
			c.PaidAt, c.Outstanding, c.Hold = &now, 0, ""
			if err := u.drop(ctx, c, paidNote); err != nil {
				return err
			}
		}
		switch {
		case c.Busy():
			// A person is at the carrier; what they record decides what is next.
		case c.Status == dom.Open:
			return u.close(ctx, c, paidNote)
		case !owesMore:
			if s := c.Step(dom.Restore, 0); s == nil || s.Status == dom.Dropped {
				if err := u.Repo.PutStep(ctx, dom.Step{TenantID: c.TenantID, CaseID: c.ID, Kind: dom.Restore, DueOn: today, Status: dom.ToDo}); err != nil {
					return err
				}
			}
		}
		return u.Repo.SaveCase(ctx, c)
	})
}

// paidNote covers a credited, written-off or cancelled bill too.
const paidNote = "nothing is owed on the bill any more"

func (u *Usecase) close(ctx context.Context, c *dom.Case, why string) error {
	now := u.Now().UTC()
	c.Status, c.Hold, c.ClosedAt = dom.Closed, "", &now
	if err := u.drop(ctx, c, why); err != nil {
		return err
	}
	f := facts(c)
	f["reason"] = why
	if err := u.emit(ctx, c.ID, "dunning.missed_payment.closed.v1", c.TenantID, c.BrandID, f); err != nil {
		return err
	}
	return u.Repo.SaveCase(ctx, c)
}

// drop takes steps nobody has started off the work list.
func (u *Usecase) drop(ctx context.Context, c *dom.Case, why string) error {
	for i := range c.Steps {
		if s := &c.Steps[i]; s.Status == dom.ToDo {
			s.Status, s.Note = dom.Dropped, why
			if err := u.Repo.SaveStep(ctx, s); err != nil {
				return err
			}
		}
	}
	return nil
}

// Disputed reports whether a bill has an open dispute. Billing asks before it
// gives money back.
func (u *Usecase) Disputed(ctx context.Context, tenantID, invoiceID string) (bool, error) {
	return u.Repo.InDispute(ctx, tenantID, invoiceID)
}

// hold says why a line may not be suspended or cancelled now, or "". A check
// that fails is itself a reason.
func (u *Usecase) hold(ctx context.Context, c *dom.Case) string {
	disputed, err := u.Repo.InDispute(ctx, c.TenantID, c.InvoiceID)
	if err != nil {
		return dom.HoldUnknown
	}
	if disputed {
		return dom.HoldDispute
	}
	held, err := u.Reviews.Held(ctx, c.TenantID, c.AccountID, c.CustomerID)
	if err != nil {
		return dom.HoldUnknown
	}
	if held {
		return dom.HoldReview
	}
	return ""
}

// ─── Carrier steps, taken by a person ────────────────────────────────────────

// Begin is asked right before the person acts at the carrier. It checks again
// that the bill is still unpaid (or, for a restore, paid) and nothing holds it.
func (u *Usecase) Begin(ctx context.Context, tenantID, stepID, actor string) (*dom.Case, error) {
	seen, kind, err := u.caseOf(ctx, tenantID, stepID)
	if err != nil {
		return nil, err
	}
	if !u.Ready() {
		return nil, dom.ErrNotConfigured
	}
	bills, err := u.Bills.Unpaid(ctx, tenantID, seen.BrandID, seen.InvoiceID)
	if err != nil {
		return nil, fmt.Errorf("%w: whether the bill is paid (%v)", dom.ErrUnchecked, err)
	}
	if paid := len(bills) == 0; paid != (kind == dom.Restore) {
		return nil, fmt.Errorf("%w: the bill was paid or is owed again; the work list updates within the hour", dom.ErrConflict)
	}
	if kind != dom.Restore {
		s, err := u.Repo.GetSettings(ctx, tenantID, seen.BrandID)
		if err != nil {
			return nil, err
		}
		if !s.Enabled {
			return nil, fmt.Errorf("%w: the brand's schedule is switched off", dom.ErrConflict)
		}
		switch u.hold(ctx, seen) {
		case "":
		case dom.HoldUnknown:
			return nil, fmt.Errorf("%w: whether a dispute or review is open", dom.ErrUnchecked)
		default:
			return nil, fmt.Errorf("%w: a dispute or review is open on this bill or account", dom.ErrHeld)
		}
	}
	return u.step(ctx, seen, stepID, func(ctx context.Context, c *dom.Case, s *dom.Step) error {
		if s.Status != dom.ToDo {
			return fmt.Errorf("%w: this step is %s", dom.ErrConflict, strings.ToLower(s.Status))
		}
		if s.Kind == dom.Suspend && c.Warning.On == nil {
			return fmt.Errorf("%w: the customer has not been warned", dom.ErrConflict)
		}
		now := u.Now().UTC()
		s.Status, s.StartedBy, s.StartedAt = dom.Started, actor, &now
		return u.record(ctx, c, s, "start", actor)
	})
}

// Release puts a started step back: the person did not do it at the carrier.
func (u *Usecase) Release(ctx context.Context, tenantID, stepID, reason, actor string) (*dom.Case, error) {
	if strings.TrimSpace(reason) == "" {
		return nil, dom.Invalid("reason is required")
	}
	seen, _, err := u.caseOf(ctx, tenantID, stepID)
	if err != nil {
		return nil, err
	}
	return u.step(ctx, seen, stepID, func(ctx context.Context, c *dom.Case, s *dom.Step) error {
		if s.Status != dom.Started {
			return fmt.Errorf("%w: this step was not started", dom.ErrConflict)
		}
		s.Status, s.Note, s.StartedBy, s.StartedAt = dom.ToDo, reason, "", nil
		if c.PaidAt != nil && s.Kind != dom.Restore {
			s.Status = dom.Dropped
		}
		return u.record(ctx, c, s, "release", actor)
	})
}

// Finish records that the carrier has done the step. It checks no hold: it has
// happened, and the record must say so.
func (u *Usecase) Finish(ctx context.Context, tenantID, stepID, carrierReference, actor string) (*dom.Case, error) {
	if strings.TrimSpace(carrierReference) == "" {
		return nil, dom.Invalid("carrier_reference is required: the carrier's transaction or ticket number")
	}
	seen, _, err := u.caseOf(ctx, tenantID, stepID)
	if err != nil {
		return nil, err
	}
	settings, err := u.Repo.GetSettings(ctx, tenantID, seen.BrandID)
	if err != nil {
		return nil, err
	}
	today, err := settings.Date(u.Now())
	if err != nil {
		return nil, err
	}
	return u.step(ctx, seen, stepID, func(ctx context.Context, c *dom.Case, s *dom.Step) error {
		if s.Status != dom.Started {
			return fmt.Errorf("%w: start the step first, so the checks are made", dom.ErrConflict)
		}
		now := u.Now().UTC()
		if err := c.Complete(s.Kind, today, now); err != nil {
			return err
		}
		s.Status, s.CarrierReference, s.DoneBy, s.DoneAt = dom.Done, carrierReference, actor, &now
		if err := u.record(ctx, c, s, "finish", actor); err != nil {
			return err
		}
		f := facts(c)
		f["step"], f["carrier_reference"], f["done_by"], f["evidence_id"] = s.Kind, carrierReference, actor, s.EvidenceID
		event := map[string]string{dom.Suspend: "suspended", dom.Cancel: "cancelled", dom.Restore: "restored"}[s.Kind]
		return u.emit(ctx, c.ID, "dunning.missed_payment."+event+".v1", c.TenantID, c.BrandID, f)
	})
}

func (u *Usecase) caseOf(ctx context.Context, tenantID, stepID string) (*dom.Case, string, error) {
	s, err := u.Repo.GetStep(ctx, tenantID, stepID)
	if err != nil {
		return nil, "", err
	}
	if s.Kind == dom.Retry {
		return nil, "", dom.Invalid("a payment retry is not done by hand")
	}
	var c *dom.Case
	err = u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		c, err = u.Repo.Lock(ctx, tenantID, s.CaseID)
		return err
	})
	return c, s.Kind, err
}

func (u *Usecase) step(ctx context.Context, seen *dom.Case, stepID string, fn func(context.Context, *dom.Case, *dom.Step) error) (*dom.Case, error) {
	var out *dom.Case
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		c, err := u.Repo.Lock(ctx, seen.TenantID, seen.ID)
		if err != nil {
			return err
		}
		for i := range c.Steps {
			if c.Steps[i].ID != stepID {
				continue
			}
			if err := fn(ctx, c, &c.Steps[i]); err != nil {
				return err
			}
			if err := u.Repo.SaveStep(ctx, &c.Steps[i]); err != nil {
				return err
			}
			out = c
			return u.Repo.SaveCase(ctx, c)
		}
		return dom.ErrNotFound
	})
	return out, err
}

// record writes the step to the Evidence Ledger; without it the step does not
// happen (ZN-ADR-012). The case version makes a second start a new fact.
func (u *Usecase) record(ctx context.Context, c *dom.Case, s *dom.Step, action, actor string) (err error) {
	fact := map[string]any{"action": action, "step": s.Kind, "step_id": s.ID, "actor": actor,
		"carrier_reference": s.CarrierReference, "note": s.Note}
	if s.Kind == dom.Suspend && c.Warning.On != nil {
		fact["warned_on"], fact["warning_message_id"], fact["warned_by"], fact["warned_how"] =
			c.Warning.On.Format(time.DateOnly), c.Warning.MessageID, c.Warning.By, c.Warning.How
	}
	s.EvidenceID, err = u.evidence(ctx, c, fact)
	return err
}

func (u *Usecase) evidence(ctx context.Context, c *dom.Case, fact map[string]any) (string, error) {
	fact["case_version"], fact["invoice_id"], fact["outstanding_minor_units"], fact["currency_code"] = c.Version, c.InvoiceID, c.Outstanding, c.CurrencyCode
	return evidenceclient.Record(ctx, u.Evidence, &evidenceclient.AppendRequest{TenantID: c.TenantID, BrandID: c.BrandID,
		AggregateType: "MissedPayment", AggregateID: c.ID, ProducerService: source, OccurredAt: u.Now().UTC(), DataResidencyRegion: c.Region,
		Payload: fact})
}
