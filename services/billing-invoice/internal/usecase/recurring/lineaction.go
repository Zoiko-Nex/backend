package recurring

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

// plansRead is how many of a customer's plans LinePlan looks through.
const plansRead = 500

// LinePlan finds the running plan of a line, which may be filed under any of
// the line's references; nil when billing has none. With a product it also
// prices the change to that plan.
func (u *Usecase) LinePlan(ctx context.Context, tenantID, customerID string, references []string, productID, priceRuleID string) (*dom.Subscription, *dom.NewPlan, error) {
	all, err := u.Repo.CustomerPlans(ctx, tenantID, customerID, plansRead)
	if err != nil {
		return nil, nil, err
	}
	var s *dom.Subscription
	for i := range all {
		if all[i].Status == dom.SubCancelled || !slices.Contains(references, all[i].LineReference) {
			continue
		}
		if s != nil {
			return nil, nil, fmt.Errorf("%w: billing has more than one running plan for this line; end the wrong one first", dom.ErrConflict)
		}
		s = &all[i]
	}
	if s == nil || productID == "" {
		return s, nil, nil
	}
	price, err := u.Catalogue.MonthlyPrice(ctx, productID, priceRuleID)
	if err != nil {
		return nil, nil, err
	}
	next := *s
	if err := next.ChangePlan(price, s.UpdatedBy); err != nil {
		return nil, nil, err
	}
	n := &dom.NewPlan{ProductID: productID, PriceRuleID: priceRuleID, PlanName: price.PlanName, MonthlyMinorUnits: price.AmountMinorUnits,
		CurrencyCode: price.CurrencyCode, From: s.NextBillOn.Format(time.DateOnly), OffersThatEnd: []string{}}
	list, err := u.Repo.Enrolments(ctx, tenantID, s.ID)
	if err != nil {
		return nil, nil, err
	}
	for _, e := range list {
		if e.Status == dom.EnrolmentActive && !slices.Contains(e.Promotion.ProductIDs, productID) {
			n.OffersThatEnd = append(n.OffersThatEnd, e.Promotion.Name)
		}
	}
	return s, n, nil
}

// ApplyLineAction brings a line's plan in step with what the carrier has done.
// Repeating one does nothing, and neither does one that a later change of the
// same line has overtaken.
func (u *Usecase) ApplyLineAction(ctx context.Context, a dom.LineAction) error {
	return u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		s, err := u.Repo.GetSubscriptionForUpdate(ctx, a.TenantID, a.SubscriptionID)
		if err != nil {
			return err
		}
		known, overtaken, err := u.Repo.LineActionSeen(ctx, a)
		if err != nil || known {
			return err
		}
		applied := false
		switch {
		case s.Status == dom.SubCancelled:
		case a.Kind == dom.LineTurnOff:
			applied = true
			_, err = u.Cancel(ctx, a.TenantID, s.ID, a.Reason, a.Actor)
		case overtaken:
		case a.Kind == dom.LineSuspend && s.Status == dom.SubActive:
			applied = true
			_, err = u.Suspend(ctx, a.TenantID, s.ID, a.Reason, a.Actor)
		// A plan stopped for a missed payment starts again when that is paid.
		case a.Kind == dom.LineResume && s.Status == dom.SubSuspended && !strings.HasPrefix(s.StatusReason, dom.MissedReasonPrefix):
			applied = true
			_, err = u.Resume(ctx, a.TenantID, s.ID, a.Reason, a.Actor)
		case a.Kind == dom.LineChangePlan && (s.ProductID != a.ProductID || s.PriceRuleID != a.PriceRuleID):
			applied = true
			_, err = u.ChangePlan(ctx, a.TenantID, s.ID, a.ProductID, a.PriceRuleID, a.Actor)
		}
		if err != nil {
			return err
		}
		return u.Repo.SaveLineAction(ctx, a, s.DataResidencyRegion, s.JurisdictionCode, applied)
	})
}
