package recurring

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

// SetInternalLine follows ordering: a line that is the group's own has an
// internal plan, and one not billed yet is held. An older word that comes late
// changes nothing. Ending the hold is always a person's decision.
func (u *Usecase) SetInternalLine(ctx context.Context, l dom.InternalLine) error {
	return u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if _, err := u.Repo.LockLine(ctx, l.TenantID, l.LineReference); err != nil {
			return err
		}
		if newer, err := u.Repo.SaveInternalLine(ctx, l); err != nil || !newer {
			return err
		}
		s, billed, err := u.Repo.LivePlanOfLine(ctx, l.TenantID, l.LineReference)
		if err != nil || s == nil || s.Internal == l.Internal {
			return err
		}
		s.Internal, s.UpdatedBy = l.Internal, l.Actor
		event := "billing.subscription.internal_changed.v1"
		if l.Internal && !billed && !s.BillingHold {
			if err := s.Hold(dom.HoldInternal, l.Actor); err != nil {
				return err
			}
			event = "billing.subscription.held.v1"
		}
		if err := u.Repo.UpdateSubscription(ctx, s); err != nil {
			return err
		}
		return u.emitPlan(ctx, s, event)
	})
}

// HoldBilling stops bills for a plan until the hold is ended.
func (u *Usecase) HoldBilling(ctx context.Context, tenantID, id, reason, actor string) (*dom.Subscription, error) {
	return u.change(ctx, tenantID, id, "billing.subscription.held.v1", func(_ context.Context, s *dom.Subscription) error {
		return s.Hold(reason, actor)
	})
}

// Release ends a hold. BilledElsewhereTo is the last day another system billed
// the line for; NeverBilledElsewhere says that none did. One of them is needed.
type Release struct {
	TenantID             string `json:"-"`
	ID                   string `json:"-"`
	Actor                string `json:"-"`
	Reason               string `json:"reason"`
	FirstBillOn          string `json:"first_bill_on"`
	BilledElsewhereTo    string `json:"billed_elsewhere_to"`
	NeverBilledElsewhere bool   `json:"never_billed_elsewhere"`
}

func (u *Usecase) ReleaseBilling(ctx context.Context, in Release) (*dom.Subscription, error) {
	if in.Actor == "" {
		return nil, dom.ErrIdentityRequired
	}
	if u.Evidence == nil {
		return nil, dom.ErrNotConfigured
	}
	if in.FirstBillOn == "" {
		return nil, dom.Invalid("first_bill_on is required")
	}
	var elsewhere *time.Time
	switch {
	case (in.BilledElsewhereTo != "") == in.NeverBilledElsewhere:
		return nil, dom.Invalid("say the last day another system billed the line for in billed_elsewhere_to, or never_billed_elsewhere")
	case in.BilledElsewhereTo != "":
		day, err := time.Parse(time.DateOnly, in.BilledElsewhereTo)
		if err != nil {
			return nil, dom.Invalid("billed_elsewhere_to must be YYYY-MM-DD")
		}
		elsewhere = &day
	}
	return u.change(ctx, in.TenantID, in.ID, "billing.subscription.hold_ended.v1", func(ctx context.Context, s *dom.Subscription) error {
		today, err := u.today(ctx, in.TenantID, s.BrandID)
		if err != nil {
			return err
		}
		first, err := firstBill(in.FirstBillOn, today)
		if err != nil {
			return err
		}
		if err := s.Release(strings.TrimSpace(in.Reason), in.Actor, first, elsewhere); err != nil {
			return err
		}
		_, err = evidenceclient.Record(ctx, u.Evidence, &evidenceclient.AppendRequest{TenantID: s.TenantID, AggregateType: "Subscription", AggregateID: s.ID,
			ProducerService: source, OccurredAt: u.Now().UTC(), JurisdictionCode: s.JurisdictionCode, DataResidencyRegion: s.DataResidencyRegion,
			CorrelationID: correlation(ctx), Payload: map[string]any{"action": "billing_hold_ended", "by": in.Actor, "reason": s.HoldReason,
				"first_bill_on": in.FirstBillOn, "billed_elsewhere_to": in.BilledElsewhereTo, "never_billed_elsewhere": in.NeverBilledElsewhere,
				"internal": s.Internal, "amount_minor_units": s.AmountMinorUnits, "currency_code": s.CurrencyCode}})
		return err
	})
}

// TrialBills works out what the brand's held plans would be billed for a month,
// before tax. Nothing is stored, numbered, sent or posted.
func (u *Usecase) TrialBills(ctx context.Context, tenantID, brandID, month string) (*dom.TrialBills, error) {
	if _, err := time.Parse("2006-01", month); err != nil {
		return nil, dom.Invalid("month must be YYYY-MM")
	}
	plans, err := u.Repo.HeldPlans(ctx, tenantID, brandID)
	if err != nil {
		return nil, err
	}
	out := &dom.TrialBills{Month: month, Lines: []dom.TrialLine{}, Totals: []dom.TrialTotal{}}
	for i := range plans {
		s := &plans[i]
		if s.StartedOn.Format("2006-01") > month {
			continue
		}
		offers, err := u.Repo.Enrolments(ctx, tenantID, s.ID)
		if err != nil {
			return nil, err
		}
		discounts, err := dom.ChooseDiscounts(s, offers)
		if err != nil {
			return nil, err
		}
		l := dom.TrialLine{SubscriptionID: s.ID, AccountID: s.AccountID, CustomerID: s.CustomerID, LineReference: s.LineReference, Internal: s.Internal,
			HoldReason: s.HoldReason, PlanName: s.PlanName, CurrencyCode: s.CurrencyCode, MonthlyMinorUnits: s.AmountMinorUnits,
			Discounts: []dom.TrialDiscount{}, NetMinorUnits: s.AmountMinorUnits}
		for _, d := range discounts {
			l.Discounts = append(l.Discounts, dom.TrialDiscount{Name: d.Name, AmountMinorUnits: d.AmountMinorUnits})
			l.NetMinorUnits -= d.AmountMinorUnits
		}
		out.Lines = append(out.Lines, l)
		at := slices.IndexFunc(out.Totals, func(t dom.TrialTotal) bool { return t.CurrencyCode == l.CurrencyCode })
		if at < 0 {
			at = len(out.Totals)
			out.Totals = append(out.Totals, dom.TrialTotal{CurrencyCode: l.CurrencyCode})
		}
		out.Totals[at].Lines++
		out.Totals[at].NetMinorUnits += l.NetMinorUnits
	}
	return out, nil
}
