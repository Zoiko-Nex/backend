package recurring

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/billing"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

// provider stands in for payments: it answers what the test says.
type provider struct {
	answer RefundAnswer
	err    error
	sent   int
}

func (p *provider) Send(context.Context, *dom.BillRefund) (RefundAnswer, error) {
	p.sent++
	return p.answer, p.err
}

func (b *bench) policy(from string, second bool, rules ...dom.RefundRule) *dom.RefundPolicy {
	b.t.Helper()
	p, err := b.PublishRefundPolicy(b.ctx, dom.RefundPolicy{TenantID: b.tenant, BrandID: b.brand, EffectiveFrom: from, Rules: rules,
		Disclosure: "shown at checkout", TermsReference: "terms", SecondPersonRequired: second, PublishedBy: "owner", Reason: "test"})
	b.must(err)
	return p
}

func (b *bench) ask(inv *billing.Invoice, refundCase string, amount int64) RefundRequest {
	return RefundRequest{TenantID: b.tenant, InvoiceID: inv.InvoiceID, Reference: uuid.NewString(), Case: refundCase, Amount: amount,
		Reason: "asked", Proof: "ticket 1", ServiceNotAvailable: refundCase == dom.CaseNoService, Actor: "clerk"}
}

func (b *bench) wants(what string, err, want error) {
	b.t.Helper()
	if !errors.Is(err, want) {
		b.t.Fatalf("%s: %v, want %v", what, err, want)
	}
}

func TestDBRefundPolicyVersions(t *testing.T) {
	b := newBench(t, true) // 5 January
	full := dom.RefundRule{Case: dom.CaseNoService, Pays: dom.PaysFull}
	v1 := b.policy("2027-01-20", true, full)
	v2 := b.policy("2027-03-01", false, full)
	if v1.Version != 1 || v2.Version != 2 {
		t.Fatalf("versions %d %d", v1.Version, v2.Version)
	}
	_, err := b.PublishRefundPolicy(b.ctx, dom.RefundPolicy{TenantID: b.tenant, BrandID: b.brand, EffectiveFrom: "2027-02-01",
		Rules: []dom.RefundRule{full}, Disclosure: "d", TermsReference: "t", PublishedBy: "owner", Reason: "r"})
	b.wants("one before a scheduled one", err, dom.ErrConflict)
	_, err = b.pool.Exec(b.ctx, `UPDATE billing.refund_policies SET disclosure = 'other' WHERE policy_id = $1`, v1.ID)
	if err == nil {
		t.Fatal("published terms were edited")
	}
	_, err = b.WithdrawRefundPolicy(b.ctx, uuid.NewString(), b.brand, v2.ID, "why", "owner")
	if err == nil {
		t.Fatal("another tenant withdrew it")
	}
	on := func(day string, want int) {
		t.Helper()
		p, err := b.policyOn(b.ctx, b.tenant, b.brand, day)
		b.must(err)
		if (p == nil && want != 0) || (p != nil && p.Version != want) {
			t.Fatalf("on %s: %+v, want version %d", day, p, want)
		}
	}
	on("2027-01-19", 0)
	on("2027-01-20", 1)
	on("2027-03-01", 2)
	_, err = b.WithdrawRefundPolicy(b.ctx, b.tenant, b.brand, v2.ID, "typo", "owner")
	b.must(err)
	on("2027-03-01", 1)
	b.now = b.now.AddDate(0, 0, 20)
	_, err = b.WithdrawRefundPolicy(b.ctx, b.tenant, b.brand, v1.ID, "why", "owner")
	b.wants("withdrawing one in force", err, dom.ErrConflict)
}

// The policy caps a refund, the tenant's choice decides who approves, and the
// bill changes only when the money has gone back.
func TestDBRefundFollowsThePolicy(t *testing.T) {
	b := newBench(t, true)
	pay := &provider{err: errors.New("payments is down")}
	b.Refunds = pay
	account := uuid.NewString()
	b.plan(b.product(2000), account, uuid.NewString())
	b.policy("2027-01-20", true, dom.RefundRule{Case: dom.CaseCancelled, Pays: dom.PaysPercent, PercentBps: 5000})
	b.policy("2027-02-10", false, dom.RefundRule{Case: dom.CaseCancelled, Pays: dom.PaysFull})
	b.bill(2)
	inv := b.bill1(account, 2)
	_, err := b.RequestRefund(b.ctx, b.ask(inv, dom.CaseCancelled, 100))
	b.wants("an unpaid bill", err, dom.ErrConflict)
	b.pay(inv)

	_, err = b.RequestRefund(b.ctx, b.ask(inv, dom.CaseCancelled, 1101))
	b.wants("more than the policy", err, dom.ErrConflict)
	other := b.ask(inv, dom.CaseCancelled, 100)
	other.TenantID = uuid.NewString()
	_, err = b.RequestRefund(b.ctx, other)
	b.wants("another tenant", err, dom.ErrNotFound)
	used := b.ask(inv, dom.CaseNoService, 100)
	used.ServiceNotAvailable = false
	_, err = b.RequestRefund(b.ctx, used)
	b.wants("no service without the statement", err, dom.ErrInvalid)

	x, err := b.RequestRefund(b.ctx, b.ask(inv, dom.CaseCancelled, 0))
	b.must(err)
	if x.Status != dom.RefundPending || x.Amount != 1100 || pay.sent != 0 {
		t.Fatalf("asked: %+v, sent %d", x, pay.sent)
	}
	_, err = b.RequestRefund(b.ctx, b.ask(inv, dom.CaseCancelled, 0))
	b.wants("the same money twice", err, dom.ErrConflict)
	_, err = b.DecideRefund(b.ctx, b.tenant, x.ID, true, "", "Clerk", false)
	b.wants("own approval", err, dom.ErrSelfApproval)

	// Approved, but payments is down: the decision stays and the bill is as it was.
	x, err = b.DecideRefund(b.ctx, b.tenant, x.ID, true, "", "finance", false)
	b.must(err)
	if x.Status != dom.RefundApproved || x.StatusNote == "" || b.bill1(account, 2).PaymentStatus != dom.Paid {
		t.Fatalf("payments down: %+v", x)
	}
	_, err = b.DecideRefund(b.ctx, b.tenant, x.ID, false, "changed my mind", "finance", false)
	b.wants("rejecting one that may have been paid", err, dom.ErrConflict)
	pay.err, pay.answer = nil, RefundAnswer{Status: "COMPLETED", EvidenceID: "ev"}
	x, err = b.SendRefund(b.ctx, b.tenant, x.ID)
	b.must(err)
	// The event then repeats what the answer already said.
	_, err = b.RefundPaid(b.ctx, b.tenant, x.ID, inv.InvoiceID, 1100, "USD", "ev")
	b.must(err)
	notes, err := b.Invoices.ListCreditNotesByInvoice(b.ctx, b.tenant, inv.InvoiceID)
	b.must(err)
	owed, err := b.Repo.LockBalance(b.ctx, b.tenant, inv.InvoiceID)
	b.must(err)
	if x.Status != dom.RefundPaid || len(notes) != 1 || notes[0].TotalCreditMinorUnits != 1100 || notes[0].TaxCreditMinorUnits != 100 ||
		owed.Outstanding() != 0 || owed.Settled != 1100 || b.bill1(account, 2).PaymentStatus != dom.Paid {
		t.Fatalf("paid: %+v, notes %+v, owed %+v", x, notes, owed)
	}
	_, err = b.RefundPaid(b.ctx, b.tenant, x.ID, inv.InvoiceID, 1101, "USD", "ev")
	b.wants("another amount", err, dom.ErrConflict)

	// The February terms are now in force, but not for this bill; they do decide
	// who approves. More than the bill's own terms is an exception.
	b.now = b.now.AddDate(0, 0, 14)
	more := b.ask(inv, dom.CaseCancelled, 1100)
	_, err = b.RequestRefund(b.ctx, more)
	b.wants("later terms used on an older bill", err, dom.ErrConflict)
	more.ExceptionReason = "goodwill"
	pay.answer = RefundAnswer{Status: "FAILED", FailureReason: "card closed"}
	x, err = b.RequestRefund(b.ctx, more)
	b.must(err)
	if x.Status != dom.RefundFailed || x.DecidedBy != "clerk" || b.bill1(account, 2).PaymentStatus != dom.Paid {
		t.Fatalf("refused by the provider: %+v", x)
	}
	pay.answer = RefundAnswer{Status: "COMPLETED", EvidenceID: "ev"}
	more.Reference = uuid.NewString()
	x, err = b.RequestRefund(b.ctx, more)
	b.must(err)
	if got := b.bill1(account, 2); x.Status != dom.RefundPaid || got.PaymentStatus != dom.Refunded || got.TotalMinorUnits != 2200 {
		t.Fatalf("all refunded: %+v, bill %s", x, got.PaymentStatus)
	}
	bills, err := b.UnpaidBills(b.ctx, b.tenant, b.brand, "", "")
	b.must(err)
	if len(bills) != 0 {
		t.Fatalf("a refunded bill is chased for payment: %+v", bills)
	}
}

// Lennox sir, 2026-12-28: a fully refunded month gives the discounted month back
// when there was no service; never for another case or a part.
func TestDBRefundGivesTheMonthBackOnce(t *testing.T) {
	b := newBench(t, true)
	b.Refunds = &provider{answer: RefundAnswer{Status: "COMPLETED", EvidenceID: "ev"}}
	product, account := b.product(4000), uuid.NewString()
	s := b.plan(product, account, uuid.NewString())
	_, err := b.Enrol(b.ctx, b.tenant, s.ID, b.offer(2, product), "agent")
	b.must(err)
	b.policy("2027-01-20", false, dom.RefundRule{Case: dom.CaseNoService, Pays: dom.PaysFull}, dom.RefundRule{Case: dom.CaseCancelled, Pays: dom.PaysFull})
	refund := func(inv *billing.Invoice, refundCase string, amount int64) {
		t.Helper()
		x, err := b.RequestRefund(b.ctx, b.ask(inv, refundCase, amount))
		b.must(err)
		if x.Status != dom.RefundPaid {
			t.Fatalf("%+v", x)
		}
	}
	cycles := func(want int, status string) {
		t.Helper()
		if n, st := b.paidCycles(s.ID); n != want || st != status {
			t.Fatalf("%d months used, offer %s; want %d %s", n, st, want, status)
		}
	}
	b.bill(2)
	feb := b.bill1(account, 2)
	b.pay(feb)
	b.bill(3)
	mar := b.bill1(account, 3)
	b.pay(mar)
	cycles(2, dom.EnrolmentExhausted)

	refund(mar, dom.CaseCancelled, 0) // the customer had service
	cycles(2, dom.EnrolmentExhausted)
	refund(feb, dom.CaseNoService, 1000) // only a part
	cycles(2, dom.EnrolmentExhausted)
	refund(feb, dom.CaseNoService, 0) // now all of it
	cycles(1, dom.EnrolmentActive)

	b.bill(4)
	b.subtotal(account, 4, 2000) // the month given back
	b.pay(b.bill1(account, 4))
	cycles(2, dom.EnrolmentExhausted)
	b.must(b.Tx.WithinTransaction(b.ctx, func(ctx context.Context) error {
		n, err := b.Repo.RestoreCycles(ctx, b.tenant, feb.InvoiceID, uuid.NewString(), "")
		if n != 0 {
			t.Errorf("given back twice")
		}
		return err
	}))
	b.bill(5)
	b.subtotal(account, 5, 4000)
}

// The 14-day guarantee DriverX publishes: counted from the plan's start to its
// cancellation, whether or not the service was used.
func TestDBGuaranteeRefund(t *testing.T) {
	b := newBench(t, true)
	pay := &provider{answer: RefundAnswer{Status: "COMPLETED", EvidenceID: "ev"}}
	b.Refunds = pay
	b.policy("2027-01-20", false, dom.RefundRule{Case: dom.CaseGuarantee, Pays: dom.PaysFull, WithinDays: 14})
	for name, c := range map[string]struct {
		cancelDay int
		want      int64
	}{"day 14": {8, 2200}, "day 15": {9, 0}} {
		b.now = time.Date(2027, 1, 25, 17, 0, 0, 0, time.UTC)
		account := uuid.NewString()
		s := b.plan(b.product(2000), account, uuid.NewString())
		b.bill(2)
		inv := b.bill1(account, 2)
		b.must(b.Settle(b.ctx, b.tenant, inv.InvoiceID, uuid.NewString(), uuid.NewString(), inv.TotalMinorUnits, "USD", b.now))
		quote := func() int64 {
			t.Helper()
			q, err := b.QuoteRefund(b.ctx, b.ask(inv, dom.CaseGuarantee, 0))
			b.must(err)
			return q.Allowed
		}
		if got := quote(); got != 0 {
			t.Fatalf("%s: %d allowed while the plan runs", name, got)
		}
		b.now = time.Date(2027, 2, c.cancelDay, 17, 0, 0, 0, time.UTC)
		_, err := b.Cancel(b.ctx, b.tenant, s.ID, "not satisfied", "agent")
		b.must(err)
		b.now = b.now.AddDate(0, 0, 10) // asked for later than the 14 days
		if got := quote(); got != c.want {
			t.Fatalf("%s: %d allowed, want %d", name, got, c.want)
		}
		if c.want == 0 {
			continue
		}
		x, err := b.RequestRefund(b.ctx, b.ask(inv, dom.CaseGuarantee, 0))
		b.must(err)
		if x.Status != dom.RefundPaid || b.bill1(account, 2).PaymentStatus != dom.Refunded {
			t.Fatalf("%s: %+v", name, x)
		}
	}
}
