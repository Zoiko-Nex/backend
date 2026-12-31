package recurring

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/billing"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/repository/postgres"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/repository/tax"
)

// bench is monthly billing on a real database, with the other services faked
// and a clock the test moves.
type bench struct {
	*Usecase
	t             *testing.T
	pool          *pgxpool.Pool
	ctx           context.Context
	now           time.Time
	tenant, brand string
	prices        map[string]dom.Price
	taxErr        map[string]error // by customer
	fallback      bool
	ledgerDown    bool
	evidence      int
	disputed      bool
	disputesDown  bool
	closed        string // the closed month
	booksDown     bool
}

func (b *bench) Closed(_ context.Context, _, period string) (bool, error) {
	if b.booksDown {
		return false, errors.New("down")
	}
	return period == b.closed, nil
}

func (b *bench) Open(context.Context, string, string) (bool, error) {
	if b.disputesDown {
		return false, errors.New("down")
	}
	return b.disputed, nil
}

func (b *bench) MonthlyPrice(_ context.Context, product, _ string) (dom.Price, error) {
	p, ok := b.prices[product]
	if !ok {
		return p, dom.ErrPriceUnusable
	}
	return p, nil
}

func (b *bench) AccountLocation(context.Context, string, string) (string, string, error) {
	return "US-NY", "us-east-1", nil
}

func (b *bench) DetermineTaxFor(_ context.Context, tenant string, r *tax.DecisionRequest) (*tax.DecisionResponse, error) {
	if tenant != b.tenant {
		b.t.Errorf("tax asked for tenant %s", tenant)
	}
	if err := b.taxErr[r.CustomerID]; err != nil {
		return nil, err
	}
	return &tax.DecisionResponse{TaxDecisionID: uuid.NewString(), TaxableAmountMinorUnits: r.TaxableAmountMinorUnits,
		TaxAmountMinorUnits: r.TaxableAmountMinorUnits / 10, CurrencyCode: r.CurrencyCode, IsFallback: b.fallback,
		Breakdown: []billing.TaxPart{{Name: "Test tax", RateBps: 1000, AmountMinorUnits: r.TaxableAmountMinorUnits / 10}}}, nil
}

func (b *bench) Append(context.Context, *evidenceclient.AppendRequest) (*evidenceclient.AppendResponse, error) {
	if b.ledgerDown {
		return nil, errors.New("down")
	}
	b.evidence++
	return &evidenceclient.AppendResponse{EvidenceID: uuid.NewString()}, nil
}

func (b *bench) Verify(context.Context, string) (*evidenceclient.VerifyResponse, error) {
	return nil, errors.New("not used")
}

// newBench is a brand ready to bill.
func newBench(t *testing.T, autoIssue bool) *bench {
	t.Helper()
	b := newBareBench(t, autoIssue)
	b.details("Example Mobile Inc.")
	return b
}

// newBareBench has not said who its bills come from.
func newBareBench(t *testing.T, autoIssue bool) *bench {
	t.Helper()
	t.Parallel()
	dsn := os.Getenv("INTEGRATION_TEST_DSN")
	if dsn == "" {
		t.Skip("INTEGRATION_TEST_DSN not set; skipping database test")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	b := &bench{t: t, pool: pool, ctx: context.Background(), tenant: uuid.NewString(), brand: uuid.NewString(),
		now: time.Date(2027, 1, 5, 15, 0, 0, 0, time.UTC), prices: map[string]dom.Price{}, taxErr: map[string]error{}}
	b.Usecase = New(Deps{Repo: postgres.NewRecurringRepository(pool), Invoices: postgres.NewInvoiceRepository(pool),
		Tx: postgres.NewTxManager(pool), Catalogue: b, Accounts: b, Tax: b, Evidence: b, Disputes: b, Periods: b, Now: func() time.Time { return b.now }})
	_, err = b.SaveSettings(b.ctx, dom.Settings{TenantID: b.tenant, BrandID: b.brand, Timezone: "America/New_York", Enabled: true,
		AutoIssue: autoIssue, ApprovedBy: "approver", Reason: "test"})
	b.must(err)
	return b
}

func (b *bench) must(err error) {
	b.t.Helper()
	if err != nil {
		b.t.Fatal(err)
	}
}

func (b *bench) product(amount int64) string {
	id := uuid.NewString()
	b.prices[id] = dom.Price{ProductID: id, PriceRuleID: uuid.NewString(), PlanName: "Plan", AmountMinorUnits: amount, CurrencyCode: "USD", TaxCategory: "TELECOM"}
	return id
}

func (b *bench) plan(product, account, customer string) *dom.Subscription {
	b.t.Helper()
	s, err := b.StartPlan(b.ctx, Start{TenantID: b.tenant, BrandID: b.brand, AccountID: account, CustomerID: customer,
		LineReference: uuid.NewString(), ProductID: product, PriceRuleID: uuid.NewString(), Actor: "agent"})
	b.must(err)
	return s
}

func (b *bench) offer(cycles int, products ...string) string {
	b.t.Helper()
	p, err := b.CreatePromotion(b.ctx, dom.Promotion{TenantID: b.tenant, BrandID: b.brand, Code: uuid.NewString(), Name: "Holiday 50%",
		PercentBps: 5000, MaxPaidCycles: cycles, ProductIDs: products, EnrolFrom: b.now.Add(-time.Hour), EnrolUntil: b.now.AddDate(0, 0, 5),
		TermsReference: "terms", CreatedBy: "writer"})
	b.must(err)
	_, err = b.ApprovePromotion(b.ctx, b.tenant, p.ID, "approver", false)
	b.must(err)
	return p.ID
}

// bill moves to noon on a month's 1st, in New York, and runs a pass.
func (b *bench) bill(month time.Month) {
	b.t.Helper()
	b.now = time.Date(2027, month, 1, 17, 0, 0, 0, time.UTC)
	brands, err := b.Repo.EnabledSettings(b.ctx)
	b.must(err)
	for _, s := range brands {
		// Only this test's brand: the tests share one database.
		if s.TenantID == b.tenant {
			if err := b.BillBrand(b.ctx, s); err != nil && !b.ledgerDown {
				b.t.Fatal(err)
			}
			return
		}
	}
	b.t.Fatal("the brand is not switched on")
}

func (b *bench) invoices(account string) []*billing.Invoice {
	b.t.Helper()
	list, err := b.Invoices.ListInvoices(b.ctx, b.tenant, account, "", 100, 0)
	b.must(err)
	return list
}

// bill1 is the account's invoice for a month.
func (b *bench) bill1(account string, month time.Month) *billing.Invoice {
	b.t.Helper()
	for _, inv := range b.invoices(account) {
		if inv.IssueDate != nil && inv.IssueDate.Month() == month {
			return inv
		}
	}
	b.t.Fatalf("no invoice for %s", month)
	return nil
}

func (b *bench) pay(inv *billing.Invoice) {
	b.t.Helper()
	b.must(b.Settle(b.ctx, b.tenant, inv.InvoiceID, uuid.NewString(), uuid.NewString(), inv.TotalMinorUnits, "USD", b.now))
}

func (b *bench) paidCycles(sub string) (int, string) {
	b.t.Helper()
	_, offers, err := b.Plan(b.ctx, b.tenant, sub)
	b.must(err)
	return offers[0].PaidCycles, offers[0].Status
}

func (b *bench) subtotal(account string, m time.Month, want int64) {
	b.t.Helper()
	if inv := b.bill1(account, m); inv.SubtotalMinorUnits != want || inv.TotalMinorUnits != want+want/10 {
		b.t.Fatalf("%s: subtotal %d total %d, want subtotal %d plus 10%% tax", m, inv.SubtotalMinorUnits, inv.TotalMinorUnits, want)
	}
}

// T5, T6: an unpaid or part-paid bill gives no new discount and uses no cycle;
// the late payment counts it once, also when the settlement arrives twice.
func TestDBLatePaymentCountsOnce(t *testing.T) {
	b := newBench(t, true)
	product, account := b.product(4000), uuid.NewString()
	s := b.plan(product, account, uuid.NewString())
	_, err := b.Enrol(b.ctx, b.tenant, s.ID, b.offer(6, product), "agent")
	b.must(err)

	b.bill(2)
	b.subtotal(account, 2, 2000)
	feb := b.bill1(account, 2)
	if feb.Status != billing.StatusIssued || feb.ApprovedBy != "approver" || feb.PaymentStatus != dom.Unpaid {
		t.Fatalf("February: %s approved by %q, %s", feb.Status, feb.ApprovedBy, feb.PaymentStatus)
	}
	lines, err := b.Invoices.GetInvoiceLineItems(b.ctx, feb.InvoiceID)
	b.must(err)
	if len(lines) != 2 || lines[0].LineKind != "PLAN" || lines[1].LineKind != "DISCOUNT" || lines[1].LineAmountMinorUnits != -2000 {
		t.Fatalf("February lines: %+v", lines)
	}

	b.bill(3) // February still unpaid
	b.subtotal(account, 3, 4000)
	if n, _ := b.paidCycles(s.ID); n != 0 {
		t.Fatalf("an unpaid bill counted: %d", n)
	}
	ref := uuid.NewString()
	b.must(b.Settle(b.ctx, b.tenant, feb.InvoiceID, ref, uuid.NewString(), 1000, "USD", b.now)) // part
	if n, _ := b.paidCycles(s.ID); n != 0 || b.bill1(account, 2).PaymentStatus != dom.PartlyPaid {
		t.Fatalf("a part payment counted: %d", n)
	}
	rest := uuid.NewString()
	for range 2 { // a repeated webhook
		b.must(b.Settle(b.ctx, b.tenant, feb.InvoiceID, rest, uuid.NewString(), 1200, "USD", b.now))
	}
	if n, _ := b.paidCycles(s.ID); n != 1 || b.bill1(account, 2).PaymentStatus != dom.Paid {
		t.Fatalf("after the late payment: %d cycles", n)
	}
	b.pay(b.bill1(account, 3))
	if n, _ := b.paidCycles(s.ID); n != 1 {
		t.Fatalf("a full-price bill counted as a discount cycle: %d", n)
	}
	b.bill(4) // out of arrears: the offer continues
	b.subtotal(account, 4, 2000)
}

// T4: exactly six paid cycles, then the normal price.
func TestDBSixPaidCyclesThenNormalPrice(t *testing.T) {
	b := newBench(t, true)
	product, account := b.product(4000), uuid.NewString()
	s := b.plan(product, account, uuid.NewString())
	_, err := b.Enrol(b.ctx, b.tenant, s.ID, b.offer(6, product), "agent")
	b.must(err)
	for m := time.February; m <= time.July; m++ {
		b.bill(m)
		b.subtotal(account, m, 2000)
		b.pay(b.bill1(account, m))
	}
	if n, st := b.paidCycles(s.ID); n != 6 || st != dom.EnrolmentExhausted {
		t.Fatalf("%d cycles, %s", n, st)
	}
	b.bill(8)
	b.subtotal(account, 8, 4000)
}

// T7, T8: an eligible change keeps the count and leaves old bills alone; a
// change out of the offer, or a cancellation, ends it for good.
func TestDBPlanChangesAndCancellation(t *testing.T) {
	b := newBench(t, true)
	small, big, outside, account := b.product(2000), b.product(6000), b.product(5000), uuid.NewString()
	promo := b.offer(6, small, big)
	s := b.plan(small, account, uuid.NewString())
	_, err := b.Enrol(b.ctx, b.tenant, s.ID, promo, "agent")
	b.must(err)
	b.bill(2)
	b.pay(b.bill1(account, 2))

	_, err = b.ChangePlan(b.ctx, b.tenant, s.ID, big, "", "agent")
	b.must(err)
	b.bill(3)
	b.subtotal(account, 2, 1000)
	b.subtotal(account, 3, 3000)
	b.pay(b.bill1(account, 3))
	if n, _ := b.paidCycles(s.ID); n != 2 {
		t.Fatalf("the change restarted the count: %d", n)
	}

	_, err = b.ChangePlan(b.ctx, b.tenant, s.ID, outside, "", "agent")
	b.must(err)
	b.bill(4)
	b.subtotal(account, 4, 5000)
	_, err = b.ChangePlan(b.ctx, b.tenant, s.ID, small, "", "agent")
	b.must(err)
	if _, err := b.Enrol(b.ctx, b.tenant, s.ID, promo, "agent"); err == nil {
		t.Fatal("joined the same offer twice")
	}
	b.bill(5)
	b.subtotal(account, 5, 2000)

	_, err = b.Cancel(b.ctx, b.tenant, s.ID, "asked to leave", "agent")
	b.must(err)
	b.bill(6)
	if n := len(b.invoices(account)); n != 4 {
		t.Fatalf("a cancelled plan was billed: %d invoices", n)
	}
	b.now = b.now.AddDate(0, 2, 0) // after the offer closed
	late := b.plan(small, uuid.NewString(), uuid.NewString())
	if _, err := b.Enrol(b.ctx, b.tenant, late.ID, promo, "agent"); !errors.Is(err, dom.ErrNotEligible) {
		t.Fatalf("joined a closed offer: %v", err)
	}
}

// Nothing is issued until a person approves, and only what they saw. One
// account's tax failure stops only that account, and is billed later.
func TestDBApprovalAndRecovery(t *testing.T) {
	b := newBench(t, false)
	product := b.product(3000)
	good, bad, badCustomer := uuid.NewString(), uuid.NewString(), uuid.NewString()
	b.plan(product, good, uuid.NewString())
	b.plan(product, good, uuid.NewString()) // two lines, one invoice
	b.plan(product, bad, badCustomer)
	b.taxErr[badCustomer] = errors.New("tax service down")

	b.bill(1)
	if runs, _ := b.Runs(b.ctx, b.tenant, b.brand); len(runs) != 0 {
		t.Fatalf("billed in the month of joining: %+v", runs)
	}
	b.bill(2)
	runs, err := b.Runs(b.ctx, b.tenant, "")
	b.must(err)
	if len(runs) != 1 || runs[0].Status != dom.RunNeedsAttention || runs[0].Invoices != 1 || runs[0].Failed != 1 {
		t.Fatalf("run: %+v", runs)
	}
	b.subtotal(good, 2, 6000)
	if st := b.bill1(good, 2).Status; st != billing.StatusPendingApproval {
		t.Fatalf("issued without approval: %s", st)
	}

	run, err := b.ApproveRun(b.ctx, b.tenant, runs[0].ID, "boss")
	b.must(err)
	if run.ApprovedBy != "boss" {
		t.Fatalf("%+v", run)
	}
	delete(b.taxErr, badCustomer) // the failed account now works, after the approval
	b.bill(2)
	if inv := b.bill1(good, 2); inv.Status != billing.StatusIssued || inv.ApprovedBy != "boss" || inv.EvidenceID == "" {
		t.Fatalf("approved invoice: %s by %q", inv.Status, inv.ApprovedBy)
	}
	if st := b.bill1(bad, 2).Status; st != billing.StatusPendingApproval {
		t.Fatalf("an invoice nobody saw was issued: %s", st)
	}
	run, err = b.Run(b.ctx, b.tenant, run.ID)
	b.must(err)
	if run.Status != dom.RunReady || run.ApprovedBy != "" || run.Failed != 0 {
		t.Fatalf("run: %+v", run)
	}

	_, err = b.ApproveRun(b.ctx, b.tenant, run.ID, "boss")
	b.must(err)
	b.ledgerDown = true
	b.bill(2)
	if st := b.bill1(bad, 2).Status; st != billing.StatusPendingApproval {
		t.Fatalf("issued without evidence: %s", st)
	}
	b.ledgerDown = false
	b.bill(2)
	run, err = b.Run(b.ctx, b.tenant, run.ID)
	b.must(err)
	if run.Status != dom.RunIssued || b.bill1(bad, 2).Status != billing.StatusIssued {
		t.Fatalf("run: %+v", run)
	}
	b.bill(2) // again: nothing new
	if len(b.invoices(good)) != 1 || len(b.invoices(bad)) != 1 {
		t.Fatal("billed twice")
	}
	if _, err := b.ApproveRun(b.ctx, b.tenant, run.ID, "boss"); !errors.Is(err, dom.ErrRunNotReady) {
		t.Fatalf("approved an issued run: %v", err)
	}
}

// Months missed while the service was down are billed once each.
func TestDBCatchesUpMissedMonths(t *testing.T) {
	b := newBench(t, true)
	account := uuid.NewString()
	b.plan(b.product(3000), account, uuid.NewString())
	b.bill(4)
	if n := len(b.invoices(account)); n != 3 {
		t.Fatalf("%d invoices, want February, March and April", n)
	}
	b.fallback = true // a made-up tax answer
	b.bill(5)
	if n := len(b.invoices(account)); n != 3 {
		t.Fatal("billed with a fallback tax decision")
	}
}

// An account that failed in a month whose run went on without it is still
// billed for that month, and the run is reopened for it.
func TestDBFailedAccountIsBilledLater(t *testing.T) {
	b := newBench(t, true)
	product, account, customer, other := b.product(3000), uuid.NewString(), uuid.NewString(), uuid.NewString()
	b.plan(product, account, customer)
	b.plan(product, other, uuid.NewString())
	b.taxErr[customer] = errors.New("down")
	b.bill(2)
	b.bill(3)
	if len(b.invoices(account)) != 0 || len(b.invoices(other)) != 2 {
		t.Fatal("one account's failure stopped the other")
	}
	delete(b.taxErr, customer)
	b.bill(3)
	if n := len(b.invoices(account)); n != 2 {
		t.Fatalf("%d invoices, want 2", n)
	}
	runs, err := b.Runs(b.ctx, b.tenant, b.brand)
	b.must(err)
	for _, r := range runs {
		if r.Status != dom.RunIssued {
			t.Errorf("%s is %s", r.PeriodStart.Format(time.DateOnly), r.Status)
		}
	}
	seen := map[string]bool{}
	for _, inv := range append(b.invoices(account), b.invoices(other)...) {
		if seen[inv.InvoiceNumber] {
			t.Errorf("number %s used twice", inv.InvoiceNumber)
		}
		seen[inv.InvoiceNumber] = true
	}
}

func TestDBWriteOff(t *testing.T) {
	b := newBench(t, true)
	product, account := b.product(4000), uuid.NewString()
	s := b.plan(product, account, uuid.NewString())
	_, err := b.Enrol(b.ctx, b.tenant, s.ID, b.offer(6, product), "agent")
	b.must(err)
	b.bill(2)
	inv := b.bill1(account, 2)
	b.writeOffRule(dom.WriteOffSettings{ApprovalMode: dom.DualControl, SuperAdminAllowed: true})

	off := func(tenant, key string, amount int64, reason, actor string) (*dom.WriteOff, error) {
		return b.WriteOff(b.ctx, WriteOffRequest{TenantID: tenant, InvoiceID: inv.InvoiceID, Reference: key, Amount: amount, Reason: reason, Actor: actor, SuperAdmin: true})
	}
	for name, try := range map[string]func() (*dom.WriteOff, error){
		"no reason":      func() (*dom.WriteOff, error) { return off(b.tenant, "k1", 0, " ", "admin") },
		"no person":      func() (*dom.WriteOff, error) { return off(b.tenant, "k1", 0, "why", "") },
		"too much":       func() (*dom.WriteOff, error) { return off(b.tenant, "k1", 2201, "why", "admin") },
		"another tenant": func() (*dom.WriteOff, error) { return off(uuid.NewString(), "k1", 0, "why", "admin") },
	} {
		if _, err := try(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	b.ledgerDown = true
	if _, err := off(b.tenant, "k1", 0, "internal", "admin"); !errors.Is(err, evidenceclient.ErrUnavailable) {
		t.Fatalf("written off without evidence: %v", err)
	}
	b.ledgerDown = false

	// With the tenant's permission a super admin acts alone, though its own staff
	// need a second person.
	w, err := off(b.tenant, "k1", 200, "goodwill", "admin")
	b.must(err)
	if w.Status != dom.WriteOffPosted || w.DecidedBy != "admin" || w.EvidenceID == "" || b.bill1(account, 2).PaymentStatus != dom.PartlyPaid {
		t.Fatalf("after a part: %+v", w)
	}
	if _, err = off(b.tenant, "k1", 200, "goodwill", "admin"); !errors.Is(err, dom.ErrConflict) {
		t.Fatalf("the same key wrote off twice: %v", err)
	}
	_, err = off(b.tenant, "k2", 0, "internal line", "admin")
	b.must(err)
	if got := b.bill1(account, 2); got.PaymentStatus != dom.WrittenOff || got.TotalMinorUnits != 2200 || got.ClosedAt == nil {
		t.Fatalf("after the rest: %s, total %d", got.PaymentStatus, got.TotalMinorUnits)
	}
	if n, _ := b.paidCycles(s.ID); n != 0 {
		t.Fatalf("a write-off counted as a paid cycle: %d", n)
	}
	b.bill(3)
	b.subtotal(account, 3, 2000) // no longer in arrears
}

func TestDBPromotionApprovalAndFixedTerms(t *testing.T) {
	b := newBench(t, true)
	mk := func() *dom.Promotion {
		p, err := b.CreatePromotion(b.ctx, dom.Promotion{TenantID: b.tenant, BrandID: b.brand, Code: "H", Name: "Holiday", PercentBps: 5000,
			MaxPaidCycles: 6, ProductIDs: []string{uuid.NewString()}, EnrolFrom: b.now, EnrolUntil: b.now.Add(time.Hour), TermsReference: "t", CreatedBy: "writer"})
		b.must(err)
		return p
	}
	p, p2 := mk(), mk()
	if p.Version != 1 || p2.Version != 2 {
		t.Fatalf("versions %d, %d", p.Version, p2.Version)
	}
	if _, err := b.ApprovePromotion(b.ctx, b.tenant, p.ID, "writer", false); !errors.Is(err, dom.ErrSelfApproval) {
		t.Fatalf("approved their own offer: %v", err)
	}
	if _, err := b.ApprovePromotion(b.ctx, b.tenant, p.ID, "writer", true); err != nil {
		t.Fatalf("a super admin acts alone: %v", err)
	}
	if _, err := b.pool.Exec(b.ctx, `UPDATE billing.promotions SET percent_bps = 9000 WHERE tenant_id = $1 AND promotion_id = $2`, b.tenant, p.ID); err == nil {
		t.Fatal("approved terms were changed")
	}
}

func TestDBOnePlanPerLineAndNoSecondWorker(t *testing.T) {
	b := newBench(t, true)
	product := b.product(3000)
	s := b.plan(product, uuid.NewString(), uuid.NewString())
	if _, err := b.StartPlan(b.ctx, Start{TenantID: b.tenant, BrandID: b.brand, AccountID: s.AccountID, CustomerID: s.CustomerID,
		LineReference: s.LineReference, ProductID: product, PriceRuleID: s.PriceRuleID, Actor: "agent"}); !errors.Is(err, dom.ErrConflict) {
		t.Fatalf("a second plan on the line: %v", err)
	}
	b.must(b.Repo.LockRun(b.ctx, b.tenant, b.brand, func(ctx context.Context) error {
		if err := b.Repo.LockRun(ctx, b.tenant, b.brand, func(context.Context) error { return nil }); !errors.Is(err, dom.ErrConflict) {
			t.Errorf("two workers at once: %v", err)
		}
		return nil
	}))
}

// A line moved to ZoikoNex is billed first from the month agreed, never for
// the time before.
func TestFirstBillOn(t *testing.T) {
	b := newBench(t, true)
	start := func(on string) (*dom.Subscription, error) {
		return b.StartPlan(b.ctx, Start{TenantID: b.tenant, BrandID: b.brand, AccountID: uuid.NewString(), CustomerID: uuid.NewString(),
			LineReference: uuid.NewString(), ProductID: b.product(1000), PriceRuleID: uuid.NewString(), Actor: "agent", FirstBillOn: on})
	}
	for on, want := range map[string]string{"": "2027-02-01", "2027-02-01": "2027-02-01", "2027-04-01": "2027-04-01"} {
		s, err := start(on)
		b.must(err)
		if got := s.NextBillOn.Format(time.DateOnly); got != want {
			t.Errorf("%q: first bill on %s, want %s", on, got, want)
		}
	}
	for _, on := range []string{"2027-01-01", "2027-03-15", "2028-06-01", "soon"} {
		if _, err := start(on); !errors.Is(err, dom.ErrInvalid) {
			t.Errorf("%q: %v", on, err)
		}
	}
}
