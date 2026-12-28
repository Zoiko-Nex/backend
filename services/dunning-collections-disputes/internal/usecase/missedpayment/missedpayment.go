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

type Deps struct {
	Repo     dom.Repository
	Outbox   outbox.Repository
	Tx       pg.TxManager
	Bills    Bills
	Reviews  Reviews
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
// hold checks and the Evidence Ledger.
func (u *Usecase) Ready() bool { return u.Bills != nil && u.Reviews != nil && u.Evidence != nil }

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
			"enabled": s.Enabled, "timezone": s.Timezone, "retry_days": s.RetryDays, "suspend_day": s.SuspendDay,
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
	brands, err := u.Repo.WorkingSettings(ctx)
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
	return errors.Join(errs...)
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
	// Asked before the transaction: another service may be slow.
	hold := ""
	if !today.Before(seen.DayZero.AddDate(0, 0, seen.SuspendDay)) {
		hold = u.hold(ctx, &seen)
	}
	return u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		c, err := u.Repo.Lock(ctx, seen.TenantID, seen.ID)
		if err != nil {
			return err
		}
		if c.Status != dom.Open && c.Status != dom.Suspended {
			return nil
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
func (u *Usecase) record(ctx context.Context, c *dom.Case, s *dom.Step, action, actor string) error {
	id, err := evidenceclient.Record(ctx, u.Evidence, &evidenceclient.AppendRequest{TenantID: c.TenantID, BrandID: c.BrandID,
		AggregateType: "MissedPayment", AggregateID: c.ID, ProducerService: source, OccurredAt: u.Now().UTC(), DataResidencyRegion: c.Region,
		Payload: map[string]any{"action": action, "step": s.Kind, "step_id": s.ID, "case_version": c.Version, "invoice_id": c.InvoiceID,
			"outstanding_minor_units": c.Outstanding, "currency_code": c.CurrencyCode, "actor": actor,
			"carrier_reference": s.CarrierReference, "note": s.Note}})
	s.EvidenceID = id
	return err
}
