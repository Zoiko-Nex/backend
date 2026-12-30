package recurring

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/packages/platform/contextkeys"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/billing"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/repository/postgres"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/repository/tax"
)

// Start keeps monthly billing going until ctx ends: on every tick, and at once
// after a request asks for it. Each pass is safe to repeat.
func (u *Usecase) Start(ctx context.Context, every time.Duration, logger *slog.Logger) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		u.Pass(ctx, logger)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-u.kick:
		}
	}
}

// Pass bills every switched-on brand that has something due, then emails what
// was issued.
func (u *Usecase) Pass(ctx context.Context, logger *slog.Logger) {
	brands, err := u.Repo.EnabledSettings(ctx)
	if err != nil {
		logger.Error("monthly billing: could not read the settings", slog.String("error", err.Error()))
		return
	}
	for _, s := range brands {
		if err := u.BillBrand(ctx, s); err != nil && ctx.Err() == nil {
			logger.Error("monthly billing: brand not finished; the next pass tries again", slog.String("tenant_id", s.TenantID),
				slog.String("brand_id", s.BrandID), slog.String("error", err.Error()))
		}
	}
	u.emailAll(ctx, brands, logger)
}

// Request asks for a pass now, for a brand that is switched on.
func (u *Usecase) Request(ctx context.Context, tenantID, brandID string) error {
	if !u.Ready() {
		return dom.ErrNotConfigured
	}
	s, err := u.Repo.GetSettings(ctx, tenantID, brandID)
	if errors.Is(err, dom.ErrNotFound) || (err == nil && !s.Enabled) {
		return dom.ErrNotEnabled
	}
	if err != nil {
		return err
	}
	u.wake()
	return nil
}

func (u *Usecase) wake() {
	select {
	case u.kick <- struct{}{}:
	default: // a pass is already waiting
	}
}

// ApproveRun approves the invoices prepared so far; they are issued next.
func (u *Usecase) ApproveRun(ctx context.Context, tenantID, runID, approver string) (*dom.Run, error) {
	if approver == "" {
		return nil, dom.ErrIdentityRequired
	}
	run, err := u.Repo.GetRun(ctx, tenantID, runID)
	if err != nil {
		return nil, err
	}
	if run.Status != dom.RunReady && run.Status != dom.RunNeedsAttention {
		return nil, fmt.Errorf("%w: it is %s", dom.ErrRunNotReady, run.Status)
	}
	if err := u.RequireBillDetails(ctx, tenantID, run.BrandID); err != nil {
		return nil, err
	}
	if err := u.Repo.ApproveRun(ctx, tenantID, runID, approver); err != nil {
		return nil, err
	}
	u.wake()
	return u.Repo.GetRun(ctx, tenantID, runID)
}

func (u *Usecase) Run(ctx context.Context, tenantID, id string) (*dom.Run, error) {
	return u.Repo.GetRun(ctx, tenantID, id)
}

func (u *Usecase) Runs(ctx context.Context, tenantID, brandID string) ([]dom.Run, error) {
	return u.Repo.ListRuns(ctx, tenantID, brandID)
}

// BillBrand prepares every month that is due, including one missed while the
// service was down, then issues what is approved.
func (u *Usecase) BillBrand(ctx context.Context, s dom.Settings) error {
	ctx = contextkeys.WithActor(contextkeys.WithTenantID(ctx, s.TenantID), serviceActor, "Machine")
	ctx = contextkeys.WithCorrelationID(ctx, uuid.NewString())
	today, err := s.Today(u.Now())
	if err != nil {
		return err
	}
	return u.Repo.LockRun(ctx, s.TenantID, s.BrandID, func(ctx context.Context) error {
		var errs []error
		worked := map[time.Time]bool{} // by month
		work := func(r dom.Run) {
			worked[r.PeriodStart] = true
			errs = append(errs, u.work(ctx, s, r))
		}
		// Oldest month first. A plan billed for a missed month becomes due for
		// the next one, so look again until no new month appears.
		for more := true; more; {
			more = false
			periods, err := u.Repo.DuePeriods(ctx, s.TenantID, s.BrandID, dom.FirstOfMonth(today))
			if err != nil {
				return errors.Join(append(errs, err)...)
			}
			for _, p := range periods {
				if worked[p] {
					continue // an account that failed just now: the next pass tries again
				}
				r, err := u.Repo.EnsureRun(ctx, s.TenantID, s.BrandID, p, serviceActor)
				if err != nil {
					return errors.Join(append(errs, err)...)
				}
				work(*r)
				more = true
				break
			}
		}
		// Runs with nothing left to prepare, waiting for approval or issue.
		runs, err := u.Repo.OpenRuns(ctx, s.TenantID, s.BrandID)
		if err != nil {
			return errors.Join(append(errs, err)...)
		}
		for _, r := range runs {
			if !worked[r.PeriodStart] {
				work(r)
			}
		}
		return errors.Join(errs...)
	})
}

// work issues what was approved, prepares what is missing, and issues that too
// when the brand is on automatic issue. An invoice added after a person's
// approval clears the approval (see write), so nobody's name goes on an invoice
// they have not seen.
func (u *Usecase) work(ctx context.Context, s dom.Settings, run dom.Run) error {
	if run.ApprovedBy != "" {
		if err := u.issue(ctx, run, run.ApprovedBy); err != nil {
			return err
		}
	}
	failed, err := u.prepare(ctx, run)
	if err != nil {
		return err
	}
	status := dom.RunReady
	if failed > 0 {
		status = dom.RunNeedsAttention
	}
	if err := u.Repo.SetRunStatus(ctx, run.TenantID, run.ID, status); err != nil {
		return err
	}
	now, err := u.Repo.GetRun(ctx, run.TenantID, run.ID)
	if err != nil {
		return err
	}
	approver := now.ApprovedBy
	if s.AutoIssue && approver == "" {
		if err := u.RequireBillDetails(ctx, run.TenantID, run.BrandID); err != nil {
			return err // the bills wait; the next pass issues them once it is there
		}
		approver = s.ApprovedBy
		if err := u.Repo.ApproveRun(ctx, run.TenantID, run.ID, approver); err != nil {
			return err
		}
	}
	if approver == "" {
		return nil
	}
	if err := u.issue(ctx, run, approver); err != nil || failed > 0 {
		return err
	}
	return u.Repo.SetRunStatus(ctx, run.TenantID, run.ID, dom.RunIssued)
}

// prepare makes the missing invoices of a run, one per account and currency.
// One account's problem never stops the others: it is written on the run.
func (u *Usecase) prepare(ctx context.Context, run dom.Run) (failed int, err error) {
	if err := u.Repo.ClearRunErrors(ctx, run.TenantID, run.ID); err != nil {
		return 0, err
	}
	due, err := u.Repo.DueSubscriptions(ctx, run.TenantID, run.BrandID, run.PeriodStart)
	if err != nil || len(due) == 0 {
		return 0, err
	}
	if err := u.Repo.SetRunStatus(ctx, run.TenantID, run.ID, dom.RunPreparing); err != nil {
		return 0, err
	}
	for len(due) > 0 {
		n := 1
		for n < len(due) && due[n].AccountID == due[0].AccountID && due[n].CurrencyCode == due[0].CurrencyCode {
			n++
		}
		plans := due[:n]
		due = due[n:]
		perr := u.invoice(ctx, run, plans)
		if perr == nil {
			continue
		}
		if ctx.Err() != nil {
			return failed, ctx.Err()
		}
		failed++
		if err := u.Repo.SaveRunItem(ctx, run.TenantID, run.ID, dom.RunItem{AccountID: plans[0].AccountID,
			CurrencyCode: plans[0].CurrencyCode, Error: perr.Error()}); err != nil {
			return failed, err
		}
	}
	return failed, nil
}

type charge struct {
	plan      dom.Subscription
	discounts []dom.Discount
	net       int64
	tax       *tax.DecisionResponse
}

type feeLine struct {
	fee dom.FeeCharge
	tax *tax.DecisionResponse
}

// invoice makes one account's invoice for the month.
func (u *Usecase) invoice(ctx context.Context, run dom.Run, plans []dom.Subscription) error {
	invoiceID := uuid.NewString()
	charges := make([]charge, 0, len(plans))
	for i := range plans {
		c, err := u.price(ctx, invoiceID, plans[i])
		if err != nil {
			return err
		}
		charges = append(charges, c)
	}
	fees, err := u.pendingFees(ctx, invoiceID, &plans[0])
	if err != nil {
		return err
	}
	return u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		for _, c := range charges {
			now, err := u.Repo.GetSubscriptionForUpdate(ctx, c.plan.TenantID, c.plan.ID)
			if err != nil {
				return err
			}
			if now.Version != c.plan.Version {
				return dom.ErrVersionConflict
			}
		}
		return u.write(ctx, run, invoiceID, charges, fees)
	})
}

// price works out one plan's discount and its tax. Tax is on what is left after
// the discount, and is never guessed.
func (u *Usecase) price(ctx context.Context, invoiceID string, s dom.Subscription) (charge, error) {
	c := charge{plan: s, net: s.AmountMinorUnits}
	offers, err := u.Repo.Enrolments(ctx, s.TenantID, s.ID)
	if err != nil {
		return c, err
	}
	if c.discounts, err = dom.ChooseDiscounts(&s, offers); err != nil {
		return c, err
	}
	for _, d := range c.discounts {
		c.net -= d.AmountMinorUnits
	}
	c.tax, err = u.taxOn(ctx, invoiceID, &s, s.TaxCategory, c.net)
	return c, err
}

func (u *Usecase) taxOn(ctx context.Context, invoiceID string, s *dom.Subscription, category string, amount int64) (*tax.DecisionResponse, error) {
	t, err := u.Tax.DetermineTaxFor(ctx, s.TenantID, &tax.DecisionRequest{AggregateType: "Invoice", AggregateID: invoiceID,
		JurisdictionCode: s.JurisdictionCode, TaxCategory: category, TaxableAmountMinorUnits: amount,
		CurrencyCode: s.CurrencyCode, CustomerID: s.CustomerID})
	switch {
	case err != nil:
		return nil, fmt.Errorf("%w: %v", billing.ErrTaxDeterminationFailed, err)
	case t == nil || t.TaxDecisionID == "" || t.IsFallback:
		return nil, fmt.Errorf("%w: the tax service gave no real decision", billing.ErrTaxDeterminationFailed)
	case t.TaxAmountMinorUnits < 0 || t.CurrencyCode != s.CurrencyCode || t.TaxableAmountMinorUnits != amount:
		return nil, fmt.Errorf("%w: the tax decision does not match the charge", billing.ErrTaxDeterminationFailed)
	}
	return t, nil
}

func (u *Usecase) write(ctx context.Context, run dom.Run, invoiceID string, charges []charge, fees []feeLine) error {
	first := charges[0].plan
	number, err := u.Repo.NextInvoiceNumber(ctx, run.TenantID, run.PeriodStart)
	if err != nil {
		return err
	}
	corr, issueOn := correlation(ctx), run.PeriodStart
	inv := &billing.Invoice{}
	created, err := inv.Create(invoiceID, run.TenantID, run.BrandID, "", first.AccountID, first.CustomerID, number, first.CurrencyCode,
		"HALF_UP", "en", "en-US", first.DataResidencyRegion, first.JurisdictionCode, run.ID, corr, corr, corr, source, serviceActor,
		&issueOn, &issueOn)
	if err != nil {
		return err
	}
	if err := u.Invoices.CreateInvoice(ctx, inv); err != nil {
		return err
	}
	if err := u.emit(ctx, "Invoice", inv.InvoiceID, created.EventType, run.TenantID, run.BrandID, created); err != nil {
		return err
	}

	start := run.PeriodStart
	next := start.AddDate(0, 1, 0)
	end := next.AddDate(0, 0, -1)
	var subtotal, taxes int64
	order := 0
	add := func(it postgres.InvoiceLineItem) error {
		order++
		it.LineItemID, it.InvoiceID, it.TenantID, it.DataResidencyRegion = uuid.NewString(), inv.InvoiceID, run.TenantID, inv.DataResidencyRegion
		it.CurrencyCode, it.Quantity, it.QuantityUnit, it.SortOrder = inv.CurrencyCode, 1, "MONTH", order
		it.UnitAmountMinorUnits = it.LineAmountMinorUnits
		it.TotalAmountMinorUnits = it.LineAmountMinorUnits + it.TaxAmountMinorUnits
		it.PeriodStart, it.PeriodEnd = &start, &end
		subtotal += it.LineAmountMinorUnits
		taxes += it.TaxAmountMinorUnits
		return u.Invoices.CreateInvoiceLineItem(ctx, &it)
	}
	for _, c := range charges {
		s := c.plan
		if err := add(postgres.InvoiceLineItem{LineKind: "PLAN", SubscriptionID: s.ID, ProductID: s.ProductID, CatalogVersionID: s.PriceRuleID,
			LineDescription: s.PlanName, LineAmountMinorUnits: s.AmountMinorUnits, TaxAmountMinorUnits: c.tax.TaxAmountMinorUnits,
			TaxCategory: s.TaxCategory, TaxDecisionID: c.tax.TaxDecisionID, TaxBreakdown: c.tax.Breakdown}); err != nil {
			return err
		}
		for _, d := range c.discounts {
			if err := add(postgres.InvoiceLineItem{LineKind: "DISCOUNT", SubscriptionID: s.ID, ProductID: s.ProductID,
				CatalogVersionID: s.PriceRuleID, LineDescription: d.Name, LineAmountMinorUnits: -d.AmountMinorUnits}); err != nil {
				return err
			}
			if err := u.Repo.AddCycle(ctx, s.TenantID, d.EnrolmentID, inv.InvoiceID, d.AmountMinorUnits); err != nil {
				return err
			}
		}
		if err := u.Repo.MarkBilled(ctx, s.TenantID, s.ID, inv.InvoiceID, start); err != nil {
			return err
		}
		s.NextBillOn, s.UpdatedBy = next, serviceActor
		if err := u.Repo.UpdateSubscription(ctx, &s); err != nil {
			return err
		}
	}

	for _, f := range fees {
		f.fee.Tax = f.tax.TaxAmountMinorUnits
		if err := u.Repo.BillFee(ctx, &f.fee, inv.InvoiceID); err != nil {
			return err
		}
		if err := add(postgres.InvoiceLineItem{LineKind: dom.LineFee, SubscriptionID: f.fee.SubscriptionID, LineDescription: f.fee.Label,
			LineAmountMinorUnits: f.fee.Amount, TaxAmountMinorUnits: f.fee.Tax, TaxCategory: f.fee.TaxCategory,
			TaxDecisionID: f.tax.TaxDecisionID, TaxBreakdown: f.tax.Breakdown}); err != nil {
			return err
		}
	}

	if _, err := inv.SetAmounts(subtotal, taxes, subtotal+taxes, inv.CurrencyCode, inv.RoundingPolicyID,
		charges[0].tax.TaxDecisionID, corr, serviceActor); err != nil {
		return err
	}
	submitted, err := inv.SubmitForApproval(corr, serviceActor)
	if err != nil {
		return err
	}
	if err := u.Invoices.UpdateInvoice(ctx, inv); err != nil {
		return err
	}
	if err := u.emit(ctx, "Invoice", inv.InvoiceID, submitted.EventType, run.TenantID, run.BrandID, submitted); err != nil {
		return err
	}
	if err := u.Repo.ApproveRun(ctx, run.TenantID, run.ID, ""); err != nil {
		return err
	}
	return u.Repo.SaveRunItem(ctx, run.TenantID, run.ID, dom.RunItem{AccountID: first.AccountID, CurrencyCode: first.CurrencyCode, InvoiceID: inv.InvoiceID})
}

// issue issues a run's approved invoices. Ones already issued, or cancelled by
// a person, are left alone.
func (u *Usecase) issue(ctx context.Context, run dom.Run, approver string) error {
	if err := u.RequireBillDetails(ctx, run.TenantID, run.BrandID); err != nil {
		return err
	}
	full, err := u.Repo.GetRun(ctx, run.TenantID, run.ID)
	if err != nil {
		return err
	}
	for _, it := range full.Items {
		if it.InvoiceStatus != billing.StatusPendingApproval {
			continue
		}
		inv, err := u.Invoices.GetInvoice(ctx, run.TenantID, it.InvoiceID)
		if err != nil || inv == nil {
			return errors.Join(err, dom.ErrNotFound)
		}
		evidenceID, err := u.record(ctx, inv, "issue", map[string]any{"approved_by": approver, "bill_run_id": run.ID})
		if err != nil {
			return fmt.Errorf("invoice %s not issued: %w", inv.InvoiceNumber, err)
		}
		err = u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
			// The approval is the run's: one decision for all its invoices.
			ev, err := inv.Issue(run.ID, approver, evidenceID, correlation(ctx), run.PeriodStart)
			if err != nil {
				return err
			}
			if err := u.Invoices.UpdateInvoice(ctx, inv); err != nil {
				return err
			}
			return u.emit(ctx, "Invoice", inv.InvoiceID, ev.EventType, run.TenantID, run.BrandID, ev)
		})
		if err != nil {
			return fmt.Errorf("invoice %s not issued: %w", inv.InvoiceNumber, err)
		}
	}
	return nil
}
