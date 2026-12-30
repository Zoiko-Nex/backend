package recurring

import (
	"context"
	"fmt"
	"time"

	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

// Disputes tells whether a bill has an open dispute.
type Disputes interface {
	Open(ctx context.Context, tenantID, invoiceID string) (bool, error)
}

// ReversePayment records that the customer's bank took a payment of a bill back.
// The bill does not change until a person records how it ended. Another report of
// a payment that is already in one changes nothing.
func (u *Usecase) ReversePayment(ctx context.Context, tenantID, invoiceID, paymentID, reference string, amount int64, currency string, at time.Time) error {
	if amount <= 0 || reference == "" {
		return dom.Invalid("a bank reversal needs its reference and an amount above zero")
	}
	return u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if _, err := u.Repo.LockBalance(ctx, tenantID, invoiceID); err != nil {
			return err
		}
		inv, err := u.issued(ctx, tenantID, invoiceID)
		if err != nil {
			return err
		}
		if currency != inv.CurrencyCode {
			return fmt.Errorf("%w: reversed in %s, invoiced in %s", dom.ErrConflict, currency, inv.CurrencyCode)
		}
		v := &dom.Reversal{TenantID: tenantID, BrandID: inv.BrandID, Region: inv.DataResidencyRegion, InvoiceID: invoiceID,
			InvoiceNumber: inv.InvoiceNumber, PaymentID: paymentID, Reference: reference, Amount: amount, CurrencyCode: currency, ReportedAt: at}
		added, err := u.Repo.AddReversal(ctx, v)
		if err != nil || !added {
			return err
		}
		return u.emitReversal(ctx, v, "opened")
	})
}

// DecideReversal records how a bank reversal ended, once. When the customer won,
// the payment comes off the bill, which is then owed again or closed by a credit
// note, and the tenant says whether the discount month is given back.
func (u *Usecase) DecideReversal(ctx context.Context, tenantID, id string, d dom.ReversalDecision, actor string) (*dom.Reversal, error) {
	if actor == "" {
		return nil, dom.ErrIdentityRequired
	}
	if err := d.Check(); err != nil {
		return nil, err
	}
	seen, err := u.Repo.GetReversal(ctx, tenantID, id)
	if err != nil {
		return nil, err
	}
	var v *dom.Reversal
	err = u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		// The bill first, as everywhere.
		owed, err := u.Repo.LockBalance(ctx, tenantID, seen.InvoiceID)
		if err != nil {
			return err
		}
		if v, err = u.Repo.LockReversal(ctx, tenantID, id); err != nil {
			return err
		}
		if v.Status != dom.ReversalOpen {
			return fmt.Errorf("%w: this bank reversal is already %s", dom.ErrConflict, v.Status)
		}
		inv, err := u.issued(ctx, tenantID, v.InvoiceID)
		if err != nil {
			return err
		}
		if v.EvidenceID, err = u.record(ctx, inv, "payment_reversal_decided", map[string]any{"reversal_id": v.ID, "payment_id": v.PaymentID,
			"reference": v.Reference, "reversed_minor_units": v.Amount, "outcome": d.Outcome, "bill": d.Bill, "discount_month": d.DiscountMonth,
			"reason": d.Reason, "decided_by": actor}); err != nil {
			return err
		}
		now := u.Now().UTC()
		v.Status, v.Bill, v.DiscountMonth, v.Reason, v.DecidedBy, v.DecidedAt = d.Outcome, d.Bill, d.DiscountMonth, d.Reason, actor, &now
		if d.Outcome == dom.ReversalCustomerWon {
			if err := u.takeBack(ctx, inv.TenantID, v, owed); err != nil {
				return err
			}
		}
		if err := u.Repo.DecideReversal(ctx, v); err != nil {
			return err
		}
		if v.DiscountMonth == dom.MonthGivenBack {
			n, err := u.Repo.RestoreCycles(ctx, tenantID, v.InvoiceID, "", v.ID)
			if err != nil {
				return err
			}
			if n == 0 {
				return fmt.Errorf("%w: this bill has no used discount month to give back", dom.ErrConflict)
			}
			if err := u.emitRestored(ctx, tenantID, v.BrandID, v.InvoiceID, "reversal_id", v.ID, n); err != nil {
				return err
			}
		}
		return u.emitReversal(ctx, v, "decided")
	})
	return v, err
}

// takeBack takes the reversed payment off the bill, and closes the bill for that
// amount when the tenant chose so.
func (u *Usecase) takeBack(ctx context.Context, tenantID string, v *dom.Reversal, owed dom.Balance) error {
	payments, err := u.Repo.BillPayments(ctx, tenantID, v.InvoiceID)
	if err != nil {
		return err
	}
	var paid, left int64
	for _, p := range payments {
		if p.PaymentID == v.PaymentID {
			paid, left = p.Amount, p.Left
		}
	}
	if v.Amount > paid {
		return fmt.Errorf("%w: %d minor units of this payment are recorded on the bill, less than the %d reversed", dom.ErrConflict, paid, v.Amount)
	}
	if v.Bill == dom.BillClosed {
		if left < 0 {
			return fmt.Errorf("%w: part of this payment was refunded, or a refund of it is waiting: reject a waiting one, otherwise choose OWED", dom.ErrConflict)
		}
		if credit := v.Amount - max(-owed.Outstanding(), 0); credit > 0 {
			inv, err := u.issued(ctx, tenantID, v.InvoiceID)
			if err != nil {
				return err
			}
			if v.CreditNoteID, err = u.credit(ctx, inv, "CN-V-"+v.ID, "PAYMENT_REVERSED", v.Reason, v.EvidenceID, credit, false); err != nil {
				return err
			}
		}
	}
	return u.receive(ctx, &dom.Receipt{TenantID: tenantID, InvoiceID: v.InvoiceID, Kind: dom.ReceiptReversal, Reference: v.ID,
		PaymentID: v.PaymentID, AmountMinorUnits: v.Amount, CurrencyCode: v.CurrencyCode, Reason: v.Reason, EvidenceID: v.EvidenceID,
		CreatedBy: v.DecidedBy, OccurredAt: *v.DecidedAt})
}

func (u *Usecase) Reversals(ctx context.Context, tenantID, invoiceID, status string, limit, offset int) ([]dom.Reversal, error) {
	return u.Repo.ListReversals(ctx, tenantID, invoiceID, status, limit, offset)
}

// mayRefund refuses a refund while the customer's bank is taking the payment
// back or the bill is disputed: the customer could be paid twice. When that
// cannot be checked, the answer is no.
func (u *Usecase) mayRefund(ctx context.Context, tenantID, invoiceID, paymentID string) error {
	if err := u.notReversed(ctx, tenantID, invoiceID, paymentID); err != nil {
		return err
	}
	if u.Disputes == nil {
		return fmt.Errorf("%w: whether the bill is disputed; the disputes connection is not set up", dom.ErrUnchecked)
	}
	disputed, err := u.Disputes.Open(ctx, tenantID, invoiceID)
	if err != nil {
		return fmt.Errorf("%w: whether the bill is disputed (%v)", dom.ErrUnchecked, err)
	}
	if disputed {
		return fmt.Errorf("%w: the bill has an open dispute; close it first", dom.ErrRefundBlocked)
	}
	return nil
}

// notReversed refuses while a bank reversal of the bill is open, and a refund
// already asked for when the bank took that payment back meanwhile. paymentID is
// empty for a new refund, whose amount is checked against what is left.
func (u *Usecase) notReversed(ctx context.Context, tenantID, invoiceID, paymentID string) error {
	open, err := u.Repo.ListReversals(ctx, tenantID, invoiceID, dom.ReversalOpen, 1, 0)
	if err != nil {
		return err
	}
	if len(open) > 0 {
		return fmt.Errorf("%w: the customer's bank is taking a payment of this bill back; record how that ended first", dom.ErrRefundBlocked)
	}
	payments, err := u.Repo.BillPayments(ctx, tenantID, invoiceID)
	if err != nil {
		return err
	}
	for _, p := range payments {
		if p.PaymentID == paymentID && p.Left < 0 {
			return fmt.Errorf("%w: the customer's bank already took this payment back", dom.ErrRefundBlocked)
		}
	}
	return nil
}

// owedAgain is when the customer last owed the bill again, after a bank reversal
// or an undone write-off: lateness counts from there, not from the first due date.
func (u *Usecase) owedAgain(ctx context.Context, tenantID, invoiceID string) (at time.Time, err error) {
	won, err := u.Repo.ListReversals(ctx, tenantID, invoiceID, dom.ReversalCustomerWon, 100, 0)
	for _, v := range won {
		if v.Bill == dom.BillOwed && v.DecidedAt.After(at) {
			at = *v.DecidedAt
		}
	}
	if err != nil {
		return at, err
	}
	posted, err := u.Repo.ListWriteOffs(ctx, tenantID, dom.WriteOffFilter{InvoiceID: invoiceID, Status: dom.WriteOffPosted, Limit: 100})
	for _, w := range posted {
		if w.Corrects != "" && w.DecidedAt.After(at) {
			at = *w.DecidedAt
		}
	}
	return at, err
}

func (u *Usecase) emitReversal(ctx context.Context, v *dom.Reversal, what string) error {
	return u.emit(ctx, "PaymentReversal", v.ID, "billing.payment_reversal."+what+".v1", v.TenantID, v.BrandID, map[string]any{
		"tenant_id": v.TenantID, "reversal": v, "correlation_id": correlation(ctx), "timestamp": u.Now().UTC()})
}
