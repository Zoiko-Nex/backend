package recurring

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

// DraftFeeRule stores a rule that charges nothing until it is published.
func (u *Usecase) DraftFeeRule(ctx context.Context, r dom.FeeRule) (*dom.FeeRule, error) {
	switch {
	case r.BrandID == "":
		return nil, dom.Invalid("brand_id is required")
	case r.CreatedBy == "":
		return nil, dom.ErrIdentityRequired
	}
	if err := r.ValidateDraft(); err != nil {
		return nil, err
	}
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := u.Repo.AddFeeRule(ctx, &r); err != nil {
			return err
		}
		return u.emitFeeRule(ctx, &r)
	})
	return &r, err
}

func (u *Usecase) FeeRules(ctx context.Context, tenantID, brandID string) ([]dom.FeeRule, error) {
	return u.Repo.FeeRules(ctx, tenantID, brandID)
}

// feeSteps are the statuses each step may start from.
var feeSteps = map[string][]string{
	dom.FeeReview:    {dom.FeeDraft},
	dom.FeePublished: {dom.FeeDraft, dom.FeeReview, dom.FeeSuspended},
	dom.FeeSuspended: {dom.FeePublished},
	dom.FeeRetired:   {dom.FeeDraft, dom.FeeReview, dom.FeePublished, dom.FeeSuspended},
}

// MoveFeeRule submits, publishes, suspends or retires a rule. Publishing is the
// tenant's own decision; a rule with something missing is refused, and told what.
func (u *Usecase) MoveFeeRule(ctx context.Context, tenantID, id, to, reason, actor string) (*dom.FeeRule, error) {
	switch {
	case actor == "":
		return nil, dom.ErrIdentityRequired
	case strings.TrimSpace(reason) == "":
		return nil, dom.Invalid("reason is required")
	}
	var r *dom.FeeRule
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		var err error
		if r, err = u.Repo.LockFeeRule(ctx, tenantID, id); err != nil {
			return err
		}
		from, allowed := r.Status, false
		for _, s := range feeSteps[to] {
			allowed = allowed || s == from
		}
		if !allowed || (to == dom.FeeSuspended && r.Kind == dom.FeePromised) {
			return fmt.Errorf("%w: a %s rule that is %s cannot become %s", dom.ErrConflict, r.Kind, from, to)
		}
		today, err := u.today(ctx, tenantID, r.BrandID)
		if err != nil {
			return err
		}
		day := today.Format(time.DateOnly)
		if to == dom.FeePublished && r.PublishedAt == nil {
			if missing := r.Missing(day); len(missing) > 0 {
				return dom.Invalid("this fee cannot be published yet: %s", strings.Join(missing, "; "))
			}
			now := u.Now().UTC()
			r.PublishedBy, r.PublishedAt = actor, &now
		}
		if to == dom.FeeRetired {
			r.RetiredOn = day
		}
		r.Status, r.StatusBy, r.StatusReason = to, actor, reason
		if err := u.Repo.SetFeeRuleStatus(ctx, r, from); err != nil {
			return err
		}
		return u.emitFeeRule(ctx, r)
	})
	return r, err
}

func (u *Usecase) emitFeeRule(ctx context.Context, r *dom.FeeRule) error {
	return u.emit(ctx, "FeeRule", r.ID, "billing.fee_rule."+strings.ToLower(r.Status)+".v1", r.TenantID, r.BrandID, map[string]any{
		"tenant_id": r.TenantID, "fee_rule": r, "correlation_id": correlation(ctx), "timestamp": u.Now().UTC()})
}

// FeeQuotes lists what a customer joining today would be charged, and what is
// promised free. A fee that is off is not listed.
func (u *Usecase) FeeQuotes(ctx context.Context, tenantID, brandID, productID, jurisdiction string) ([]dom.FeeQuote, error) {
	today, err := u.today(ctx, tenantID, brandID)
	if err != nil {
		return nil, err
	}
	rules, err := u.Repo.FeeRules(ctx, tenantID, brandID)
	if err != nil {
		return nil, err
	}
	day := today.Format(time.DateOnly)
	out := []dom.FeeQuote{}
	for _, t := range dom.FeeTypes {
		r, why := dom.PickFee(rules, t, productID, jurisdiction, day, day)
		if r == nil && why != dom.NoFeePromised {
			continue
		}
		q := dom.FeeQuote{Type: t, Free: r == nil}
		if r == nil {
			r = dom.PromiseFor(rules, t, productID, day, day)
		} else if r.PercentBps > 0 {
			q.PercentBps, q.MaxMinorUnits, q.CurrencyCode = r.PercentBps, r.Limit(jurisdiction), r.CurrencyCode
		} else {
			if q.Amount, err = r.Amount(0, jurisdiction); err != nil {
				return nil, err
			}
			q.CurrencyCode = r.CurrencyCode
		}
		q.Label, q.Disclosure, q.RuleID, q.Version, q.GraceDays = r.Label, r.Disclosure, r.ID, r.Version, r.GraceDays
		out = append(out, q)
	}
	return out, nil
}

// FeeEvent is something that happened and may carry a fee. The service that saw
// it happen reports it, after checking that no dispute, fraud or Safe Connections
// case holds the customer: billing cannot see those.
type FeeEvent struct {
	TenantID, Type, Reference string
	SubscriptionID            string // for every fee but a late payment
	InvoiceID                 string // for a late payment
	OccurredAt                time.Time
	NoHold                    bool
}

// ChargeFee puts the fee on the account's next bill, once per event, or answers
// why there is none.
func (u *Usecase) ChargeFee(ctx context.Context, e FeeEvent) (*dom.FeeOutcome, error) {
	late := e.Type == dom.FeeLatePayment
	switch {
	case !dom.KnownFee(e.Type):
		return nil, dom.Invalid("fee_type is not one of the fees")
	case !e.NoHold:
		return nil, dom.Invalid("no_hold must be true: no dispute, fraud or Safe Connections case holds this customer")
	case late && (e.InvoiceID == "" || e.SubscriptionID != ""):
		return nil, dom.Invalid("a LATE_PAYMENT names the invoice_id only")
	case !late && (e.SubscriptionID == "" || e.InvoiceID != ""):
		return nil, dom.Invalid("this fee names the subscription_id only")
	case !late && strings.TrimSpace(e.Reference) == "":
		return nil, dom.Invalid("event_reference is required")
	case !late && (e.OccurredAt.IsZero() || e.OccurredAt.After(u.Now())):
		return nil, dom.Invalid("occurred_at is required and cannot be later than now")
	}
	if late {
		// A bill is late once, however often it is reported.
		e.Reference, e.OccurredAt = e.InvoiceID, u.Now()
	}
	var out *dom.FeeOutcome
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		c, err := u.Repo.FeeChargeFor(ctx, e.TenantID, e.Type, e.Reference)
		if err == nil {
			if c.SubscriptionID != e.SubscriptionID && !late {
				return fmt.Errorf("%w: this event_reference was used for another plan", dom.ErrConflict)
			}
			out = &dom.FeeOutcome{Charged: true, Fee: c}
			return nil
		}
		if !errors.Is(err, dom.ErrNotFound) {
			return err
		}
		var owed int64
		plans := []string{e.SubscriptionID}
		var due time.Time
		if late {
			if plans, owed, due, err = u.overdue(ctx, e.TenantID, e.InvoiceID); err != nil {
				return err
			}
		}
		var s *dom.Subscription
		var rule *dom.FeeRule
		var day string
		for i, id := range plans {
			plan, err := u.Repo.GetSubscription(ctx, e.TenantID, id)
			if err != nil {
				return err
			}
			if plan.BillingHold {
				out = &dom.FeeOutcome{Reason: dom.NoFeeOnHold}
				return nil
			}
			r, why, on, err := u.feeFor(ctx, plan, e)
			if err != nil {
				return err
			}
			if r == nil {
				out = &dom.FeeOutcome{Reason: why}
				return nil
			}
			if i > 0 && r.ID != rule.ID {
				out = &dom.FeeOutcome{Reason: dom.NoFeeMixedPlans}
				return nil
			}
			s, rule, day = plan, r, on
		}
		if s == nil {
			out = &dom.FeeOutcome{Reason: dom.NoFeeOff}
			return nil
		}
		if late {
			if last := due.AddDate(0, 0, *rule.GraceDays).Format(time.DateOnly); day <= last {
				out = &dom.FeeOutcome{Reason: dom.NoFeeNotLate}
				return nil
			}
		}
		amount, err := rule.Amount(owed, s.JurisdictionCode)
		if err != nil {
			return err
		}
		if amount <= 0 || (late && owed <= 0) || rule.CurrencyCode != s.CurrencyCode {
			out = &dom.FeeOutcome{Reason: dom.NoFeeNothingOwed}
			return nil
		}
		c = &dom.FeeCharge{TenantID: s.TenantID, BrandID: s.BrandID, Region: s.DataResidencyRegion, AccountID: s.AccountID, CustomerID: s.CustomerID,
			SubscriptionID: s.ID, RuleID: rule.ID, Type: e.Type, EventReference: e.Reference, OccurredAt: e.OccurredAt.UTC(), LateInvoiceID: e.InvoiceID,
			Jurisdiction: s.JurisdictionCode, Label: rule.Label, TaxCategory: rule.TaxCategory, Refundable: rule.Refundable, Base: owed,
			Amount: amount, CurrencyCode: s.CurrencyCode}
		if c.EvidenceID, err = evidenceclient.Record(ctx, u.Evidence, &evidenceclient.AppendRequest{TenantID: s.TenantID, AggregateType: "FeeRule",
			AggregateID: rule.ID, ProducerService: source, OccurredAt: u.Now().UTC(), JurisdictionCode: s.JurisdictionCode,
			DataResidencyRegion: s.DataResidencyRegion, CorrelationID: correlation(ctx),
			Payload: map[string]any{"action": "fee_charged", "fee_rule": rule, "fee": c}}); err != nil {
			return err
		}
		added, err := u.Repo.AddFeeCharge(ctx, c)
		if err != nil {
			return err
		}
		out = &dom.FeeOutcome{Charged: true, Fee: c}
		if !added {
			return nil // the same event, reported at the same moment
		}
		return u.emitFee(ctx, c, "charged")
	})
	return out, err
}

// feeFor picks the rule for one plan and answers the day the event counts as.
func (u *Usecase) feeFor(ctx context.Context, s *dom.Subscription, e FeeEvent) (*dom.FeeRule, string, string, error) {
	settings, err := u.Repo.GetSettings(ctx, s.TenantID, s.BrandID)
	if err != nil {
		return nil, "", "", err
	}
	on, err := settings.Today(e.OccurredAt)
	if err != nil {
		return nil, "", "", err
	}
	rules, err := u.Repo.FeeRules(ctx, s.TenantID, s.BrandID)
	if err != nil {
		return nil, "", "", err
	}
	day := on.Format(time.DateOnly)
	r, why := dom.PickFee(rules, e.Type, s.ProductID, s.JurisdictionCode, s.StartedOn.Format(time.DateOnly), day)
	return r, why, day, nil
}

// overdue answers the plans on a bill, what is owed on it without earlier late
// fees, and the day it became due: never before the day it was issued, because a
// monthly bill is dated the 1st even when it is approved later.
func (u *Usecase) overdue(ctx context.Context, tenantID, invoiceID string) (plans []string, owed int64, due time.Time, err error) {
	balance, err := u.Repo.LockBalance(ctx, tenantID, invoiceID)
	if err != nil {
		return nil, 0, due, err
	}
	inv, err := u.issued(ctx, tenantID, invoiceID)
	if err != nil {
		return nil, 0, due, err
	}
	if inv.DueDate == nil || inv.IssuedAt == nil {
		return nil, 0, due, fmt.Errorf("%w: the invoice has no due date or issue time", dom.ErrConflict)
	}
	settings, err := u.Repo.GetSettings(ctx, tenantID, inv.BrandID)
	if err != nil {
		return nil, 0, due, err
	}
	from, err := u.owedAgain(ctx, tenantID, invoiceID)
	if err != nil {
		return nil, 0, due, err
	}
	if inv.IssuedAt.After(from) {
		from = *inv.IssuedAt
	}
	if due, err = settings.Today(from); err != nil {
		return nil, 0, due, err
	}
	if inv.DueDate.After(due) {
		due = *inv.DueDate
	}
	owed = balance.Outstanding()
	items, err := u.Invoices.GetInvoiceLineItems(ctx, invoiceID)
	if err != nil {
		return nil, 0, due, err
	}
	seen := map[string]bool{}
	for _, it := range items {
		if it.LineKind == "PLAN" && !seen[it.SubscriptionID] {
			seen[it.SubscriptionID] = true
			plans = append(plans, it.SubscriptionID)
		}
	}
	fees, err := u.Repo.FeeCharges(ctx, tenantID, "", invoiceID, dom.FeeBilled, 1000, 0)
	for _, f := range fees {
		if f.Type == dom.FeeLatePayment {
			owed -= f.Amount + f.Tax
		}
	}
	return plans, max(owed, 0), due, err
}

// pendingFees prices the tax of what waits for an account's bill.
func (u *Usecase) pendingFees(ctx context.Context, invoiceID string, s *dom.Subscription) ([]feeLine, error) {
	fees, err := u.Repo.PendingFees(ctx, s.TenantID, s.BrandID, s.AccountID, s.CurrencyCode)
	if err != nil {
		return nil, err
	}
	out := make([]feeLine, 0, len(fees))
	for _, f := range fees {
		t, err := u.taxOn(ctx, invoiceID, s, f.TaxCategory, f.Amount)
		if err != nil {
			return nil, err
		}
		out = append(out, feeLine{fee: f, tax: t})
	}
	return out, nil
}

// WaiveFee drops a fee before it is billed. A billed one is a refund's business.
func (u *Usecase) WaiveFee(ctx context.Context, tenantID, id, reason, actor string) (*dom.FeeCharge, error) {
	switch {
	case actor == "":
		return nil, dom.ErrIdentityRequired
	case strings.TrimSpace(reason) == "":
		return nil, dom.Invalid("reason is required")
	}
	var c *dom.FeeCharge
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) (err error) {
		if c, err = u.Repo.WaiveFee(ctx, tenantID, id, reason, actor); err != nil {
			return err
		}
		return u.emitFee(ctx, c, "waived")
	})
	return c, err
}

func (u *Usecase) FeeCharges(ctx context.Context, tenantID, accountID, invoiceID, status string, limit, offset int) ([]dom.FeeCharge, error) {
	return u.Repo.FeeCharges(ctx, tenantID, accountID, invoiceID, status, limit, offset)
}

func (u *Usecase) emitFee(ctx context.Context, c *dom.FeeCharge, what string) error {
	return u.emit(ctx, "FeeCharge", c.ID, "billing.fee."+what+".v1", c.TenantID, c.BrandID, map[string]any{
		"tenant_id": c.TenantID, "fee": c, "correlation_id": correlation(ctx), "timestamp": u.Now().UTC()})
}
