package missedpayment

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"
	dom "zoikonex/dunning-collections-disputes/internal/domain/missedpayment"
	pg "zoikonex/dunning-collections-disputes/internal/repository/postgres"
)

// bench is the schedule on a real database, with the other services faked and a
// clock the test moves.
type bench struct {
	*Usecase
	t             *testing.T
	pool          *pgxpool.Pool
	ctx           context.Context
	now           time.Time
	tenant, brand string
	bills         map[string]dom.Bill
	billingDown   bool
	held          bool
	reviewDown    bool
	ledgerDown    bool
	mailStatus    string // how customer-account answers; ACCEPTED when empty
	mailDown      bool
	mail          []string
	fee           dom.LateFee // billing's answer; OFF when empty
	feeDown       bool
	feeAsks       int
}

func (b *bench) Late(context.Context, string, string) (dom.LateFee, error) {
	b.feeAsks++
	if b.feeDown {
		return dom.LateFee{}, errors.New("down")
	}
	if b.fee == (dom.LateFee{}) {
		return dom.LateFee{Reason: "OFF"}, nil
	}
	return b.fee, nil
}

func (b *bench) Unpaid(_ context.Context, _, _, invoice string) ([]dom.Bill, error) {
	if b.billingDown {
		return nil, errors.New("billing is down")
	}
	var out []dom.Bill
	for id, bill := range b.bills {
		if invoice == "" || id == invoice {
			out = append(out, bill)
		}
	}
	return out, nil
}

func (b *bench) Held(context.Context, string, string, string) (bool, error) {
	if b.reviewDown {
		return false, errors.New("down")
	}
	return b.held, nil
}

func (b *bench) Send(_ context.Context, _ *dom.Case, n dom.Notice) (dom.NoticeAnswer, error) {
	if b.mailDown {
		return dom.NoticeAnswer{}, errors.New("down")
	}
	line := n.Kind
	for _, d := range []*time.Time{n.SuspendOn, n.CancelOn} {
		if d != nil {
			line += " " + d.Format("01-02")
		}
	}
	b.mail = append(b.mail, line)
	if b.mailStatus != "" {
		return dom.NoticeAnswer{MessageID: n.Reference, Status: b.mailStatus, Reason: "WHY"}, nil
	}
	at := b.now
	return dom.NoticeAnswer{MessageID: n.Reference, Status: dom.NoticeAccepted, AcceptedAt: &at}, nil
}

func (b *bench) told(want string) {
	b.t.Helper()
	if got := strings.Join(b.mail, ", "); got != want {
		b.t.Fatalf("%s: the customer was told %q, want %q", b.now.Format(time.DateOnly), got, want)
	}
}

func (b *bench) Append(context.Context, *evidenceclient.AppendRequest) (*evidenceclient.AppendResponse, error) {
	if b.ledgerDown {
		return nil, errors.New("down")
	}
	return &evidenceclient.AppendResponse{EvidenceID: uuid.NewString()}, nil
}

func (b *bench) Verify(context.Context, string) (*evidenceclient.VerifyResponse, error) {
	return nil, errors.New("not used")
}

func newBench(t *testing.T) *bench {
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
	b := &bench{t: t, pool: pool, ctx: context.Background(), tenant: uuid.NewString(), brand: uuid.NewString(), bills: map[string]dom.Bill{}}
	b.Usecase = New(Deps{Repo: pg.NewMissedPaymentRepository(pool), Outbox: pg.NewOutboxRepository(pool), Tx: pg.NewTxManager(pool),
		Bills: b, Reviews: b, Notices: b, Fees: b, Evidence: b, Now: func() time.Time { return b.now }})
	b.on(1)
	b.settings(true)
	return b
}

// on moves the clock to noon in New York on a day counted from 1 January 2027.
func (b *bench) on(day int) { b.now = time.Date(2027, 1, day, 17, 0, 0, 0, time.UTC) }

func (b *bench) must(err error) {
	b.t.Helper()
	if err != nil {
		b.t.Fatal(err)
	}
}

func (b *bench) settings(enabled bool) {
	b.t.Helper()
	_, err := b.SaveSettings(b.ctx, dom.Settings{TenantID: b.tenant, BrandID: b.brand, Timezone: "America/New_York", Enabled: enabled,
		Schedule: dom.DefaultSchedule, ApprovedBy: "admin", Reason: "test"})
	b.must(err)
}

func (b *bench) bill(account string) string {
	id := uuid.NewString()
	b.bills[id] = dom.Bill{InvoiceID: id, InvoiceNumber: "INV-" + id[:6], AccountID: account, CustomerID: uuid.NewString(), Region: "us-east-1",
		Outstanding: 2200, CurrencyCode: "USD", IssuedAt: b.now,
		Plans: []dom.Plan{{SubscriptionID: uuid.NewString(), LineReference: "line", PlanName: "Plan", Status: "ACTIVE"}}}
	return id
}

func (b *bench) work(day int) {
	b.t.Helper()
	b.on(day)
	b.must(b.pass())
}

func (b *bench) pass() error {
	all, err := b.Repo.WorkingSettings(b.ctx, b.now.Add(-dom.NoticePeriod))
	b.must(err)
	for _, s := range all {
		if s.TenantID == b.tenant {
			return b.WorkBrand(b.ctx, s)
		}
	}
	return nil
}

// A bill staff already chase by hand is not followed twice.
func TestDBManualCaseIsLeftAlone(t *testing.T) {
	b := newBench(t)
	inv := b.bill(uuid.NewString())
	_, err := b.pool.Exec(b.ctx, `INSERT INTO dunning.cases (tenant_id, brand_id, invoice_id, customer_id, status, overdue_amount_minor_units, currency_code)
		VALUES ($1, $2, $3, $4, 'WARNING', 100, 'USD')`, b.tenant, b.brand, inv, uuid.NewString())
	b.must(err)
	b.work(8)
	b.want(inv, " ")
}

func (b *bench) of(invoice string) dom.Case {
	b.t.Helper()
	all, err := b.List(b.ctx, b.tenant, b.brand, "", 200, 0)
	b.must(err)
	for _, c := range all {
		if c.InvoiceID == invoice {
			return c
		}
	}
	return dom.Case{}
}

// want compares the case's status, hold and steps in one line.
func (b *bench) want(invoice, want string) {
	b.t.Helper()
	c := b.of(invoice)
	got := c.Status + " " + c.Hold
	for _, s := range c.Steps {
		if s.Kind != dom.Retry {
			got += fmt.Sprintf(" %s=%s", s.Kind, s.Status)
		}
	}
	if got != want {
		b.t.Fatalf("%s: %q, want %q", b.now.Format(time.DateOnly), got, want)
	}
}

func (b *bench) step(invoice, kind string) string {
	b.t.Helper()
	c := b.of(invoice)
	s := c.Step(kind, 0)
	if s == nil {
		b.t.Fatalf("no %s step", kind)
	}
	return s.ID
}

func (b *bench) do(invoice, kind string) {
	b.t.Helper()
	id := b.step(invoice, kind)
	_, err := b.Begin(b.ctx, b.tenant, id, "agent")
	b.must(err)
	_, err = b.Finish(b.ctx, b.tenant, id, "carrier-1", "agent")
	b.must(err)
}

func (b *bench) refused(err, want error) {
	b.t.Helper()
	if !errors.Is(err, want) {
		b.t.Fatalf("got %v, want %v", err, want)
	}
}

func (b *bench) events() string {
	b.t.Helper()
	rows, err := b.pool.Query(b.ctx, `SELECT event_type FROM dunning.outbox WHERE tenant_id = $1 AND aggregate_type = 'MissedPayment'
		AND event_type LIKE 'dunning.missed_payment.%' ORDER BY created_at, event_type`, b.tenant)
	b.must(err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var e string
		b.must(rows.Scan(&e))
		out = append(out, strings.TrimSuffix(strings.TrimPrefix(e, "dunning.missed_payment."), ".v1"))
	}
	return strings.Join(out, " ")
}

func TestDBUnpaidBillIsSuspendedThenCancelled(t *testing.T) {
	b := newBench(t)
	inv := b.bill(uuid.NewString())
	b.work(1)
	b.want(inv, "OPEN ")
	b.told("")
	b.work(2)
	b.told("PAYMENT_WARNING 01-08")
	b.work(7)
	b.want(inv, "OPEN ")
	b.work(8)
	b.want(inv, "OPEN  SUSPEND=TO_DO")
	b.work(8) // a second pass adds nothing
	c := b.of(inv)
	if len(c.Steps) != 4 {
		t.Fatalf("%d steps, want 3 retries and 1 suspend", len(c.Steps))
	}
	for _, s := range c.Steps {
		if s.Kind == dom.Retry && (s.Status != dom.NotMade || s.Note != noCharge) {
			t.Errorf("a retry that charged nothing is shown as %s %q", s.Status, s.Note)
		}
	}
	_, err := b.Finish(b.ctx, b.tenant, b.step(inv, dom.Suspend), "x", "agent")
	b.refused(err, dom.ErrConflict) // not without the checks of Begin
	b.do(inv, dom.Suspend)
	b.want(inv, "SUSPENDED  SUSPEND=DONE")
	b.work(8)
	b.told("PAYMENT_WARNING 01-08, LINE_SUSPENDED 01-31")
	b.work(30)
	b.want(inv, "SUSPENDED  SUSPEND=DONE")
	b.work(31)
	b.want(inv, "SUSPENDED  SUSPEND=DONE CANCEL=TO_DO")
	b.do(inv, dom.Cancel)
	b.work(32)
	b.work(60)
	b.told("PAYMENT_WARNING 01-08, LINE_SUSPENDED 01-31, LINE_CANCELLED")
	b.want(inv, "CANCELLED  SUSPEND=DONE CANCEL=DONE")
	if got := b.events(); got != "opened suspended cancelled" {
		t.Errorf("events %q", got)
	}
}

func TestDBPaidBillIsClosedOrRestored(t *testing.T) {
	b := newBench(t)
	account := uuid.NewString()
	early, late, other := b.bill(uuid.NewString()), b.bill(account), b.bill(account)
	b.work(2)
	b.work(8)
	b.do(late, dom.Suspend)
	delete(b.bills, early)
	delete(b.bills, late)
	b.work(9)
	b.want(early, "CLOSED  SUSPEND=DROPPED")
	b.want(late, "SUSPENDED  SUSPEND=DONE") // the account still owes another bill
	delete(b.bills, other)
	b.work(10)
	b.want(late, "SUSPENDED  SUSPEND=DONE RESTORE=TO_DO")
	b.do(late, dom.Restore)
	b.want(late, "CLOSED  SUSPEND=DONE RESTORE=DONE")
	b.settings(false) // the brand is switched off, and still tells its customer
	b.work(11)
	if last := b.mail[len(b.mail)-1]; last != dom.RestoredMessage {
		t.Errorf("last message %q", last)
	}
	b.work(60)
	b.want(late, "CLOSED  SUSPEND=DONE RESTORE=DONE")
}

func TestDBNothingIsSuspendedOnHold(t *testing.T) {
	b := newBench(t)
	inv := b.bill(uuid.NewString())
	b.work(2)
	b.held = true
	b.work(8)
	b.want(inv, "OPEN UNDER_REVIEW")
	b.held, b.reviewDown = false, true
	b.work(9)
	b.want(inv, "OPEN CHECK_FAILED")
	b.reviewDown = false
	b.work(10)
	b.want(inv, "OPEN ") // the date in the first warning passed while on hold
	b.told("PAYMENT_WARNING 01-08, PAYMENT_WARNING 01-16")
	b.work(16)
	b.want(inv, "OPEN  SUSPEND=TO_DO")
	id := b.step(inv, dom.Suspend)

	b.held = true // it opened after the step was listed
	_, err := b.Begin(b.ctx, b.tenant, id, "agent")
	b.refused(err, dom.ErrHeld)
	b.held, b.billingDown = false, true
	_, err = b.Begin(b.ctx, b.tenant, id, "agent")
	b.refused(err, dom.ErrUnchecked)
	b.billingDown, b.ledgerDown = false, true
	_, err = b.Begin(b.ctx, b.tenant, id, "agent")
	b.refused(err, evidenceclient.ErrUnavailable)
	b.ledgerDown = false

	_, err = b.pool.Exec(b.ctx, `INSERT INTO dunning.disputes (tenant_id, brand_id, invoice_id, dispute_reason, disputed_amount_minor_units, currency_code)
		VALUES ($1, $2, $3, 'INCORRECT_AMOUNT', 100, 'USD')`, b.tenant, b.brand, inv)
	b.must(err)
	_, err = b.Begin(b.ctx, b.tenant, id, "agent")
	b.refused(err, dom.ErrHeld)
	b.work(17)
	b.want(inv, "OPEN DISPUTE SUSPEND=DROPPED")

	_, err = b.Begin(b.ctx, uuid.NewString(), id, "agent") // another tenant
	b.refused(err, dom.ErrNotFound)
}

// Billing not answering must never look like everyone having paid.
func TestDBBillingDownChangesNothing(t *testing.T) {
	b := newBench(t)
	inv := b.bill(uuid.NewString())
	b.work(2)
	b.work(8)
	b.billingDown = true
	b.on(9)
	if b.pass() == nil {
		t.Fatal("the failure was not reported")
	}
	b.want(inv, "OPEN  SUSPEND=TO_DO")
}

func TestDBSwitchedOffAndOnAgain(t *testing.T) {
	b := newBench(t)
	open, suspended := b.bill(uuid.NewString()), b.bill(uuid.NewString())
	b.work(2)
	b.work(8)
	b.do(suspended, dom.Suspend)
	b.settings(false)
	later := b.bill(uuid.NewString())
	delete(b.bills, suspended)
	b.work(9)
	b.want(open, "OPEN  SUSPEND=DROPPED")
	b.want(suspended, "SUSPENDED  SUSPEND=DONE RESTORE=TO_DO") // paid, so still restored
	b.do(suspended, dom.Restore)
	b.want(later, " ")
	_, err := b.Begin(b.ctx, b.tenant, b.step(open, dom.Suspend), "agent")
	b.refused(err, dom.ErrConflict)

	b.on(40)
	b.settings(true)
	b.work(40)
	b.want(open, "OPEN  SUSPEND=DROPPED") // counted again from the day it was switched on
	b.work(41)
	b.work(47)
	b.want(open, "OPEN  SUSPEND=TO_DO")
	b.want(later, "OPEN  SUSPEND=TO_DO")
}

func TestDBPersonAtTheCarrier(t *testing.T) {
	b := newBench(t)
	inv := b.bill(uuid.NewString())
	b.work(2)
	b.work(8)
	id := b.step(inv, dom.Suspend)
	_, err := b.Begin(b.ctx, b.tenant, id, "agent")
	b.must(err)
	_, err = b.Begin(b.ctx, b.tenant, id, "second agent")
	b.refused(err, dom.ErrConflict)
	_, err = b.Release(b.ctx, b.tenant, id, "carrier site is down", "agent")
	b.must(err)
	b.want(inv, "OPEN  SUSPEND=TO_DO")

	// The customer pays while the agent is suspending the line.
	_, err = b.Begin(b.ctx, b.tenant, id, "agent")
	b.must(err)
	delete(b.bills, inv)
	b.work(8)
	b.want(inv, "OPEN  SUSPEND=STARTED")
	_, err = b.Finish(b.ctx, b.tenant, id, "carrier-1", "agent")
	b.must(err)
	b.work(8)
	b.want(inv, "SUSPENDED  SUSPEND=DONE RESTORE=TO_DO")
}

func TestDBPlansSuspendedOrCancelledElsewhere(t *testing.T) {
	b := newBench(t)
	second, gone := b.bill(uuid.NewString()), b.bill(uuid.NewString())
	b.work(2)
	set := func(id, status string, missed bool) {
		bill := b.bills[id]
		bill.Plans = []dom.Plan{{SubscriptionID: bill.Plans[0].SubscriptionID, Status: status, MissedPayment: missed}}
		b.bills[id] = bill
	}
	set(second, "SUSPENDED", true)
	set(gone, "CANCELLED", false)
	b.work(8)
	b.want(second, "SUSPENDED ")
	b.want(gone, "CLOSED ")
}

// An event is sent again until it is sent, and never overtaken by the next one
// about the same record.
func TestDBEventsAreNotLostOrReordered(t *testing.T) {
	b := newBench(t)
	inv := b.bill(uuid.NewString())
	b.work(2)
	b.work(8)
	b.do(inv, dom.Suspend)
	pending := func() (id, event string) {
		msgs, err := b.Outbox.GetPending(b.ctx, 100000)
		b.must(err)
		n := 0
		for _, m := range msgs {
			if m.AggregateID == b.of(inv).ID {
				id, event = m.ID, m.EventType
				n++
				if !strings.Contains(m.PayloadJSON, `"payload": {`) || !strings.Contains(m.PayloadJSON, inv) {
					t.Errorf("the event does not carry its own facts: %s", m.PayloadJSON)
				}
			}
		}
		if n != 1 {
			t.Fatalf("%d events of one record offered at once", n)
		}
		return id, event
	}
	id, event := pending()
	b.must(b.Outbox.MarkFailed(b.ctx, id, "kafka is away"))
	if again, _ := pending(); again != id || event != "dunning.missed_payment.opened.v1" {
		t.Fatalf("after a failed send: %s then %s (%s)", id, again, event)
	}
	b.must(b.Outbox.MarkProcessed(b.ctx, id))
	if _, event = pending(); event != "dunning.missed_payment.suspended.v1" {
		t.Fatalf("next event %s", event)
	}
}

// Nobody is suspended without a warning, and a late one moves the suspension.
func TestDBNoSuspensionWithoutAWarning(t *testing.T) {
	b := newBench(t)
	inv, called := b.bill(uuid.NewString()), b.bill(uuid.NewString())
	b.mailStatus = "NOT_SENT"
	b.work(2)
	b.work(20)
	b.want(inv, "OPEN ")
	if w := b.of(inv).Warning; w.On != nil || w.Status != "NOT_SENT" || w.Reason != "WHY" || w.MessageID == "" {
		t.Fatalf("%+v", w)
	}
	b.mailDown = true
	if b.pass() == nil {
		t.Error("a warning nobody could ask for was not reported")
	}

	// No email reaches this customer, so a person phones.
	id := b.of(called).ID
	_, err := b.RecordWarning(b.ctx, b.tenant, id, " ", "agent")
	b.refused(err, dom.ErrInvalid)
	b.ledgerDown = true
	_, err = b.RecordWarning(b.ctx, b.tenant, id, "phone", "agent")
	b.refused(err, evidenceclient.ErrUnavailable)
	b.ledgerDown = false
	_, err = b.RecordWarning(b.ctx, uuid.NewString(), id, "phone", "agent")
	b.refused(err, dom.ErrNotFound)
	_, err = b.RecordWarning(b.ctx, b.tenant, id, "phone", "agent")
	b.must(err)
	_, err = b.RecordWarning(b.ctx, b.tenant, id, "phone", "agent")
	b.refused(err, dom.ErrConflict)

	b.mailDown, b.mailStatus, b.mail = false, "", nil
	b.work(21)
	b.told("PAYMENT_WARNING 01-27")
	b.work(26)
	b.want(called, "OPEN  SUSPEND=TO_DO")
	b.want(inv, "OPEN ")
	b.work(27)
	b.want(inv, "OPEN  SUSPEND=TO_DO")
	b.do(called, dom.Suspend)
}

// Billing is asked once a day, never on hold or before the warning, and no more
// once there is a fee. Its silence never stops the schedule.
func TestDBLateFeeIsReported(t *testing.T) {
	b := newBench(t)
	inv := b.bill(uuid.NewString())
	asked := func(want int) {
		t.Helper()
		if b.feeAsks != want {
			t.Fatalf("%s: billing asked %d times, want %d", b.now.Format(time.DateOnly), b.feeAsks, want)
		}
	}
	b.work(2) // the warning goes out today
	asked(0)
	b.work(3)
	b.work(3)
	asked(1)
	if f := b.of(inv).LateFee; f.Reason != "OFF" || f.ID != "" || f.AskedOn == nil {
		t.Fatalf("%+v", f)
	}
	b.held = true
	b.work(4)
	b.held, b.reviewDown = false, true
	b.work(5)
	asked(1)
	b.reviewDown, b.feeDown = false, true
	b.work(6) // warned again after the hold
	b.on(7)
	if b.pass() == nil {
		t.Error("a bill billing could not be asked about was not reported")
	}
	asked(2)
	b.feeDown, b.fee = false, dom.LateFee{ID: uuid.NewString(), Amount: 100}
	b.work(7)
	b.work(8)
	b.work(9)
	asked(3)
	if f := b.of(inv).LateFee; f.ID != b.fee.ID || f.Amount != 100 || f.Reason != "" {
		t.Fatalf("%+v", f)
	}
	b.work(12)
	b.want(inv, "OPEN  SUSPEND=TO_DO")
}
