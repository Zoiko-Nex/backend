package recurring

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/billing"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

// reversed bills February with a discount, pays it and has the bank take the
// payment back.
func (b *bench) reversed() (planID string, inv *billing.Invoice, v dom.Reversal) {
	b.t.Helper()
	b.now = time.Date(2027, 1, 5, 17, 0, 0, 0, time.UTC)
	product, account, payment := b.product(4000), uuid.NewString(), uuid.NewString()
	s := b.plan(product, account, uuid.NewString())
	_, err := b.Enrol(b.ctx, b.tenant, s.ID, b.offer(1, product), "agent")
	b.must(err)
	b.bill(2)
	inv = b.bill1(account, 2)
	b.must(b.Settle(b.ctx, b.tenant, inv.InvoiceID, uuid.NewString(), payment, 2200, "USD", b.now))
	reference := uuid.NewString()
	for range 2 { // reported twice
		b.must(b.ReversePayment(b.ctx, b.tenant, inv.InvoiceID, payment, reference, 2200, "USD", b.now))
	}
	b.must(b.ReversePayment(b.ctx, b.tenant, inv.InvoiceID, payment, uuid.NewString(), 2200, "USD", b.now))
	open, err := b.Reversals(b.ctx, b.tenant, inv.InvoiceID, dom.ReversalOpen, 50, 0)
	b.must(err)
	if len(open) != 1 || b.bill1(account, 2).PaymentStatus != dom.Paid {
		b.t.Fatalf("open reversals %+v, bill %s", open, b.bill1(account, 2).PaymentStatus)
	}
	return s.ID, inv, open[0]
}

func TestDBBankReversal(t *testing.T) {
	b := newBench(t, true)
	months := func(plan string, want int) {
		t.Helper()
		if n, _ := b.paidCycles(plan); n != want {
			t.Fatalf("%d discount months used, want %d", n, want)
		}
	}
	decide := func(v dom.Reversal, d dom.ReversalDecision) (*dom.Reversal, error) {
		d.Reason = "bank letter"
		return b.DecideReversal(b.ctx, b.tenant, v.ID, d, "clerk")
	}
	status := func(inv *billing.Invoice, want string, owed int64) {
		t.Helper()
		got, err := b.Repo.LockBalance(b.ctx, b.tenant, inv.InvoiceID)
		b.must(err)
		if now := b.bill1(inv.AccountID, 2).PaymentStatus; now != want || got.Outstanding() != owed {
			t.Fatalf("bill %s owing %d, want %s owing %d", now, got.Outstanding(), want, owed)
		}
	}

	// The tenant wins: the payment stands.
	plan, inv, v := b.reversed()
	_, err := b.DecideReversal(b.ctx, uuid.NewString(), v.ID, dom.ReversalDecision{Outcome: dom.ReversalTenantWon, Reason: "r"}, "clerk")
	b.wants("another tenant", err, dom.ErrNotFound)
	_, err = decide(v, dom.ReversalDecision{Outcome: dom.ReversalTenantWon, DiscountMonth: dom.MonthGivenBack})
	b.wants("a month back on a payment that stands", err, dom.ErrInvalid)
	_, err = decide(v, dom.ReversalDecision{Outcome: dom.ReversalTenantWon})
	b.must(err)
	_, err = decide(v, dom.ReversalDecision{Outcome: dom.ReversalCustomerWon, Bill: dom.BillOwed})
	b.wants("decided twice", err, dom.ErrConflict)
	status(inv, dom.Paid, 0)
	months(plan, 1)

	// The customer wins and still owes the bill: the month is not given back.
	plan, inv, v = b.reversed()
	_, err = decide(v, dom.ReversalDecision{Outcome: dom.ReversalCustomerWon, Bill: dom.BillOwed, DiscountMonth: dom.MonthGivenBack})
	b.wants("a month back on a bill still owed", err, dom.ErrInvalid)
	b.ledgerDown = true
	if _, err = decide(v, dom.ReversalDecision{Outcome: dom.ReversalCustomerWon, Bill: dom.BillOwed}); err == nil {
		t.Fatal("decided without evidence")
	}
	b.ledgerDown = false
	_, err = decide(v, dom.ReversalDecision{Outcome: dom.ReversalCustomerWon, Bill: dom.BillOwed})
	b.must(err)
	status(inv, dom.Unpaid, 2200)
	months(plan, 1)
	// Lateness starts again: no late fee or missed-payment step for the past.
	unpaid, err := b.UnpaidBills(b.ctx, b.tenant, inv.BrandID, inv.InvoiceID, "")
	b.must(err)
	if len(unpaid) != 1 || !unpaid[0].IssuedAt.Equal(b.now) {
		t.Fatalf("unpaid from %+v, want %s", unpaid, b.now)
	}
	_, _, due, err := b.overdue(b.ctx, b.tenant, inv.InvoiceID)
	b.must(err)
	if due.Format(time.DateOnly) != b.now.Format(time.DateOnly) {
		t.Fatalf("late from %s, want %s", due, b.now)
	}

	// Closed: nothing is owed, and the month is back only when the tenant says so.
	plan, inv, v = b.reversed()
	got, err := decide(v, dom.ReversalDecision{Outcome: dom.ReversalCustomerWon, Bill: dom.BillClosed})
	b.must(err)
	if got.DiscountMonth != dom.MonthKept || got.CreditNoteID == "" {
		t.Fatalf("%+v", got)
	}
	status(inv, dom.Credited, 0)
	months(plan, 1)
	plan, inv, v = b.reversed()
	_, err = decide(v, dom.ReversalDecision{Outcome: dom.ReversalCustomerWon, Bill: dom.BillClosed, DiscountMonth: dom.MonthGivenBack})
	b.must(err)
	status(inv, dom.Credited, 0)
	months(plan, 0)
	b.bill(3)
	b.subtotal(inv.AccountID, 3, 2000) // the offer runs again
}

// A customer is never paid twice: no refund while the bank takes the payment
// back or the bill is disputed, nor when that is not known.
func TestDBNoRefundDuringADispute(t *testing.T) {
	b := newBench(t, true)
	pay := &provider{answer: RefundAnswer{Status: "COMPLETED", EvidenceID: "ev"}}
	b.Refunds = pay
	_, inv, v := b.reversed()
	ask := func() (*dom.BillRefund, error) {
		q := b.ask(inv, dom.CaseOther, 500)
		q.ExceptionReason = "goodwill"
		return b.RequestRefund(b.ctx, q)
	}
	_, err := ask()
	b.wants("a refund during a bank reversal", err, dom.ErrRefundBlocked)
	_, err = b.DecideReversal(b.ctx, b.tenant, v.ID, dom.ReversalDecision{Outcome: dom.ReversalTenantWon, Reason: "r"}, "clerk")
	b.must(err)
	b.disputed = true
	_, err = ask()
	b.wants("a refund during a dispute", err, dom.ErrRefundBlocked)
	b.disputed, b.disputesDown = false, true
	_, err = ask()
	b.wants("a refund nobody could check", err, dom.ErrUnchecked)
	b.disputesDown = false

	waiting, err := ask()
	b.must(err)
	b.disputed = true // opened while it waits
	_, err = b.DecideRefund(b.ctx, b.tenant, waiting.ID, true, "", "finance", false)
	b.wants("approving it", err, dom.ErrRefundBlocked)
	b.disputed = false

	// Asked for before the bank took the payment back: it can only be rejected.
	b.must(b.ReversePayment(b.ctx, b.tenant, inv.InvoiceID, v.PaymentID, uuid.NewString(), 2200, "USD", b.now))
	second, err := b.Reversals(b.ctx, b.tenant, inv.InvoiceID, dom.ReversalOpen, 50, 0)
	b.must(err)
	won := dom.ReversalDecision{Outcome: dom.ReversalCustomerWon, Bill: dom.BillClosed, Reason: "r"}
	_, err = b.DecideReversal(b.ctx, b.tenant, second[0].ID, won, "clerk")
	b.wants("closing a bill with a refund waiting", err, dom.ErrConflict)
	won.Bill = dom.BillOwed
	_, err = b.DecideReversal(b.ctx, b.tenant, second[0].ID, won, "clerk")
	b.must(err)
	_, err = b.DecideRefund(b.ctx, b.tenant, waiting.ID, true, "", "finance", false)
	b.wants("refunding what the bank took back", err, dom.ErrRefundBlocked)
	_, err = b.DecideRefund(b.ctx, b.tenant, waiting.ID, false, "the bank paid it", "finance", false)
	b.must(err)

	_, inv, v = b.reversed()
	_, err = b.DecideReversal(b.ctx, b.tenant, v.ID, dom.ReversalDecision{Outcome: dom.ReversalTenantWon, Reason: "r"}, "clerk")
	b.must(err)
	waiting, err = ask()
	b.must(err)
	pay.answer = RefundAnswer{Status: "PROCESSING"}
	_, err = b.DecideRefund(b.ctx, b.tenant, waiting.ID, true, "", "finance", false)
	b.must(err)
	b.disputed = true
	_, err = b.SendRefund(b.ctx, b.tenant, waiting.ID)
	b.wants("sending it again", err, dom.ErrRefundBlocked)
	if pay.sent != 1 {
		t.Fatalf("payments was asked %d times", pay.sent)
	}
}
