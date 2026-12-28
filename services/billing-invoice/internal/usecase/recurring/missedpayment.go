package recurring

import (
	"context"

	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

// unpaidPage is how many unpaid bills one answer holds.
const unpaidPage = 200

func (u *Usecase) UnpaidBills(ctx context.Context, tenantID, brandID, invoiceID, after string) ([]dom.UnpaidBill, error) {
	if brandID == "" {
		return nil, dom.Invalid("brand_id is required")
	}
	return u.Repo.UnpaidBills(ctx, tenantID, brandID, invoiceID, after, unpaidPage)
}

// MissedPayment changes the bill's plans after the carrier has suspended,
// restored or cancelled their lines. A plan already in that state, or suspended
// for another reason, is left alone, so repeating an event is harmless.
func (u *Usecase) MissedPayment(ctx context.Context, tenantID, invoiceID, outcome string, subscriptionIDs []string) error {
	reason := dom.MissedReasonPrefix + invoiceID
	for _, id := range subscriptionIDs {
		s, err := u.Repo.GetSubscription(ctx, tenantID, id)
		if err != nil {
			return err
		}
		switch {
		case outcome == dom.MissedSuspended && s.Status == dom.SubActive:
			_, err = u.Suspend(ctx, tenantID, id, reason, serviceActor)
		case outcome == dom.MissedRestored && s.Status == dom.SubSuspended && s.StatusReason == reason:
			_, err = u.Resume(ctx, tenantID, id, reason+": paid", serviceActor)
		case outcome == dom.MissedCancelled && s.Status != dom.SubCancelled:
			_, err = u.Cancel(ctx, tenantID, id, reason, serviceActor)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
