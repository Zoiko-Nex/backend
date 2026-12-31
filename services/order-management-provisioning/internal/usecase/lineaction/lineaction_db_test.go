package lineaction_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"

	activationdom "zoikonex/order-management-provisioning/internal/domain/activation"
	dom "zoikonex/order-management-provisioning/internal/domain/lineaction"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	"zoikonex/order-management-provisioning/internal/usecase/activation"
	uc "zoikonex/order-management-provisioning/internal/usecase/lineaction"
)

// bench is line actions on a real database, with the carrier and the ledger
// faked and a clock the test moves. Needs INTEGRATION_TEST_DSN.
type bench struct {
	*uc.Usecase
	t        *testing.T
	pool     *pgxpool.Pool
	ctx      context.Context
	now      time.Time
	tenant   string
	brand    string
	customer string

	status     string // what the carrier's record says
	readErr    error
	sendErr    error
	sent       []string
	ledgerDown bool
	number     string // the number the carrier's record shows
}

func (b *bench) Configured(string, string) bool { return true }

func (b *bench) ChangeLine(_ context.Context, a *dom.Action) (string, error) {
	if b.sendErr != nil {
		return "", b.sendErr
	}
	b.sent = append(b.sent, a.Kind)
	b.status = activationdom.ProviderPending
	return "ZN-1", nil
}

func (b *bench) LineUsage(_ context.Context, l *dom.Line) (*dom.Usage, error) {
	return &dom.Usage{Allowances: []dom.Allowance{{Category: l.MSISDN}}}, nil
}

func (b *bench) ESIMCode(_ context.Context, l *dom.Line) (*dom.ESIMCode, error) {
	return &dom.ESIMCode{MediaType: "image/png", Image: []byte(l.ICCID)}, nil
}

func (b *bench) LineChangeStatus(context.Context, *dom.Action) (*activation.ProviderStatus, error) {
	if b.readErr != nil {
		return nil, b.readErr
	}
	st := &activation.ProviderStatus{Status: b.status, MSISDN: b.number}
	if b.status == activationdom.ProviderConfirmed {
		st.ConfirmedBy = activationdom.ProviderConfirmed
	}
	return st, nil
}

func (b *bench) PlanReference(_ context.Context, _, _, product string) (string, error) {
	return "PLAN-" + product[:4], nil
}

func newBench(t *testing.T) *bench {
	t.Helper()
	dsn := os.Getenv("INTEGRATION_TEST_DSN")
	if dsn == "" {
		t.Skip("INTEGRATION_TEST_DSN not set")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	b := &bench{t: t, pool: pool, ctx: context.Background(), now: time.Now().UTC().Truncate(time.Second), tenant: uuid.NewString(),
		brand: uuid.NewString(), customer: uuid.NewString(), status: activationdom.ProviderNotSent}
	stock, ok := pgstore.NewActivationRepository(pool).(uc.SIMStock)
	if !ok {
		t.Fatal("no stock")
	}
	b.Usecase = uc.New(uc.Deps{Repo: pgstore.NewLineActionRepository(pool), SIMs: pgstore.NewSIMRepository(pool),
		Provisioning: pgstore.NewProvisioningRepository(pool), Stock: stock, Plans: b, Gateway: b, Evidence: &ledger{b: b},
		Outbox: pgstore.NewOutboxRepository(pool), Tx: pgstore.NewTxManager(pool), Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now: func() time.Time { return b.now }})
	return b
}

// ledger answers for the Evidence Ledger.
type ledger struct {
	evidenceclient.NoOpClient
	b *bench
}

func (l *ledger) Append(context.Context, *evidenceclient.AppendRequest) (*evidenceclient.AppendResponse, error) {
	if l.b.ledgerDown {
		return nil, errors.New("down")
	}
	return &evidenceclient.AppendResponse{EvidenceID: uuid.NewString()}, nil
}

func (b *bench) exec(sql string, args ...any) {
	b.t.Helper()
	if _, err := b.pool.Exec(b.ctx, sql, args...); err != nil {
		b.t.Fatalf("%s: %v", sql, err)
	}
}

func (b *bench) one(sql string, args ...any) (v string) {
	b.t.Helper()
	if err := b.pool.QueryRow(b.ctx, sql, args...).Scan(&v); err != nil {
		b.t.Fatalf("%s: %v", sql, err)
	}
	return v
}

func iccid() string { return fmt.Sprintf("8901240%012d", rand.Int63n(1e12)) }

// line adds a line in service with its order, provisioning and activation.
func (b *bench) line() (simID, activationID string) {
	b.t.Helper()
	simID, activationID = uuid.NewString(), uuid.NewString()
	order, prov, account, product := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	b.exec(`INSERT INTO ordering.orders (order_id, tenant_id, brand_id, account_id, customer_id, catalog_version_id, currency_code, order_type, status) VALUES ($1,$2,$3,$4,$5,'v1','USD','NEW_SERVICE','ACTIVE')`,
		order, b.tenant, b.brand, account, b.customer)
	b.exec(`INSERT INTO ordering.provisioning_records (provisioning_id, order_id, tenant_id, brand_id, customer_id, account_id, product_id, service_type, status)
		VALUES ($1,$2,$3,$4,$5,$6,$7,'MOBILE','ACTIVATED')`, prov, order, b.tenant, b.brand, b.customer, account, product)
	b.exec(`INSERT INTO ordering.sim_records (sim_id, tenant_id, brand_id, iccid, msisdn, sim_type, status, assigned_customer_id, assigned_account_id, order_id, provisioning_id)
		VALUES ($1,$2,$3,$4,'2065550100','PHYSICAL','ACTIVATED',$5,$6,$7,$8)`, simID, b.tenant, b.brand, iccid(), b.customer, account, order, prov)
	// A line accepted after migration 000016 carries a VERIFIED carrier snapshot
	// (synthetic codes and fingerprint; the trigger refuses an insert without one).
	b.exec(`INSERT INTO ordering.order_activations (activation_id, tenant_id, brand_id, external_order_reference, request_fingerprint, order_id, provisioning_id,
		customer_id, account_id, product_id, sim_type, sim_id, plan_reference, billing_reference, postal_code, payment_provider, payment_authorization_ref,
		payment_amount_minor, payment_currency, status, deadline_at, confirmed_by, msisdn, confirmed_at,
		carrier_verification, expected_provider_plan, expected_provider_billing_code, catalogue_mapping_fingerprint,
		catalogue_mapping_verified_at, carrier_codes_verified_at)
		VALUES ($1::uuid,$2,$3,$1::uuid::text,'fp',$4,$5,$6,$7,$8,'PHYSICAL',$9,'PLAN-old','B1','10001','stripe',$1::uuid::text,1000,'USD','ACTIVE',NOW(),'x','2065550100',NOW(),
		'VERIFIED','SYN-IT-PLAN','SYN-IT-BILLING','sha256:0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f',NOW(),NOW())`,
		activationID, b.tenant, b.brand, order, prov, b.customer, account, product, simID)
	return simID, activationID
}

func (b *bench) stock(simType string) (simID, number string) {
	b.t.Helper()
	simID, number = uuid.NewString(), iccid()
	b.exec(`INSERT INTO ordering.sim_records (sim_id, tenant_id, brand_id, iccid, sim_type, status, provider_verification)
		VALUES ($1,$2,$3,$4,$5,'INVENTORY','VERIFIED')`, simID, b.tenant, b.brand, number, simType)
	return simID, number
}

func (b *bench) ask(simID, kind string, edit ...func(*uc.Request)) (*dom.Action, error) {
	r := uc.Request{TenantID: b.tenant, CustomerID: b.customer, RequestKey: uuid.NewString(), SIMID: simID, Kind: kind, Reason: "customer asked",
		CheckID: uuid.NewString(), CheckMethod: "EMAIL_CODE", Actor: "agent-1"}
	for _, e := range edit {
		e(&r)
	}
	return b.Submit(b.ctx, r)
}

func (b *bench) must(a *dom.Action, err error) *dom.Action {
	b.t.Helper()
	if err != nil {
		b.t.Fatal(err)
	}
	return a
}

// step lets the action be looked at once, after the given wait.
func (b *bench) step(a *dom.Action, wait time.Duration) *dom.Action {
	b.t.Helper()
	b.now = b.now.Add(wait)
	now := b.must(b.Repo.Get(b.ctx, b.tenant, a.ID, false))
	if err := b.Advance(b.ctx, now); err != nil {
		b.t.Fatal(err)
	}
	return b.must(b.Repo.Get(b.ctx, b.tenant, a.ID, false))
}

func (b *bench) state(simID string) string {
	b.t.Helper()
	return b.one(`SELECT status FROM ordering.sim_records WHERE sim_id = $1`, simID)
}

func (b *bench) events(id string) []string {
	b.t.Helper()
	rows, err := b.pool.Query(b.ctx, `SELECT event_type FROM ordering.outbox WHERE aggregate_id::text = $1 ORDER BY created_at`, id)
	if err != nil {
		b.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		out = append(out, s)
	}
	return out
}

func TestSuspendResumeAndTurnOffFollowTheCarrier(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	simID, activationID := b.line()
	prov := b.one(`SELECT provisioning_id::text FROM ordering.sim_records WHERE sim_id = $1`, simID)
	for _, c := range []struct{ kind, sim, prov string }{
		{dom.Suspend, "SUSPENDED", "SUSPENDED"}, {dom.Resume, "ACTIVATED", "ACTIVATED"}, {dom.TurnOff, "TERMINATED", "DEACTIVATED"},
	} {
		b.status = activationdom.ProviderNotSent
		before := b.state(simID)
		a := b.must(b.ask(simID, c.kind))
		a = b.step(a, 0)
		if a.Status != dom.Sent || a.SentAt == nil || b.state(simID) != before {
			t.Fatalf("%s: accepted is not done: %+v, line %s", c.kind, a, b.state(simID))
		}
		a = b.step(a, time.Minute)
		if a.Status != dom.Sent {
			t.Fatalf("%s: %+v", c.kind, a)
		}
		b.status = activationdom.ProviderConfirmed
		a = b.step(a, time.Minute)
		if a.Status != dom.Done || a.ConfirmedBy == "" || a.EvidenceID == "" || a.ProviderRef != "ZN-1" {
			t.Fatalf("%s: %+v", c.kind, a)
		}
		if got := b.state(simID); got != c.sim {
			t.Errorf("%s: line %s", c.kind, got)
		}
		if got := b.one(`SELECT status FROM ordering.provisioning_records WHERE provisioning_id = $1`, prov); got != c.prov {
			t.Errorf("%s: provisioning %s", c.kind, got)
		}
		if got := b.events(a.ID); !slices.Equal(got, []string{dom.EventRequested, dom.EventCompleted}) {
			t.Errorf("%s: events %v", c.kind, got)
		}
	}
	if !slices.Equal(b.sent, []string{dom.Suspend, dom.Resume, dom.TurnOff}) {
		t.Errorf("sent %v", b.sent)
	}
	repo := pgstore.NewActivationRepository(b.pool).(activation.ActiveLister)
	if live, err := repo.ListActive(b.ctx, b.tenant, "", 10); err != nil || len(live) != 0 {
		t.Errorf("a line turned off is still listed as live: %v, %v (%s)", live, err, activationID)
	}
}

func TestChangeSIMMovesTheLine(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	old, activationID := b.line()
	next, number := b.stock("PHYSICAL")
	oldICCID := b.one(`SELECT iccid FROM ordering.sim_records WHERE sim_id = $1`, old)
	prov := b.one(`SELECT provisioning_id::text FROM ordering.sim_records WHERE sim_id = $1`, old)
	a := b.must(b.ask(old, dom.ChangeSIM, func(r *uc.Request) { r.NewSIMType, r.NewICCID = "PHYSICAL", number }))
	if b.state(next) != "ASSIGNED" || b.state(old) != "ACTIVATED" {
		t.Fatalf("while waiting: new %s, old %s", b.state(next), b.state(old))
	}
	a = b.step(a, 0)
	b.status = activationdom.ProviderConfirmed
	a = b.step(a, time.Minute)
	if a.Status != dom.Done || b.state(old) != "REPLACED" || b.state(next) != "ACTIVATED" {
		t.Fatalf("%+v: new %s, old %s", a, b.state(next), b.state(old))
	}
	l, err := b.Line(b.ctx, b.tenant, b.customer, next)
	if err != nil || l.MSISDN != "2065550100" || l.ProvisioningID != prov || l.OpenAction != "" {
		t.Fatalf("%+v, %v", l, err)
	}
	// Billing may have filed the plan under anything the line has been called.
	for _, want := range []string{activationID, prov, "2065550100", "12065550100", old, next, oldICCID, number} {
		if !slices.Contains(l.References, want) {
			t.Errorf("reference %s is missing in %v", want, l.References)
		}
	}
	if got := b.events(next); !slices.Equal(got, []string{"sim.record.assigned.v1", "sim.record.activated.v1"}) {
		t.Errorf("new SIM's events %v", got)
	}
}

func TestChangeSIMOfASuspendedLineStaysSuspended(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	old, _ := b.line()
	next, _ := b.stock("ESIM")
	b.exec(`UPDATE ordering.sim_records SET status = 'SUSPENDED' WHERE sim_id = $1`, old)
	a := b.step(b.must(b.ask(old, dom.ChangeSIM, func(r *uc.Request) { r.NewSIMType = "ESIM" })), 0)
	b.status = activationdom.ProviderConfirmed
	if a = b.step(a, time.Minute); a.Status != dom.Done || b.state(next) != "SUSPENDED" {
		t.Fatalf("%+v: %s", a, b.state(next))
	}
}

func TestChangePlanIsRecordedOnlyWhenItHappened(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	simID, activationID := b.line()
	product := uuid.NewString()
	a := b.step(b.must(b.ask(simID, dom.ChangePlan, func(r *uc.Request) { r.ProductID, r.PriceRuleID, r.PlanName = product, uuid.NewString(), "Unlimited" })), 0)
	plan := func() string {
		return b.one(`SELECT plan_reference FROM ordering.order_activations WHERE activation_id = $1`, activationID)
	}
	if plan() != "PLAN-old" {
		t.Fatal("the plan changed before the carrier did it")
	}
	b.status = activationdom.ProviderConfirmed
	if a = b.step(a, time.Minute); a.Status != dom.Done || plan() != "PLAN-"+product[:4] {
		t.Fatalf("%+v: %s", a, plan())
	}
	b.status = activationdom.ProviderNotSent
	if _, err := b.ask(simID, dom.ChangePlan, func(r *uc.Request) { r.ProductID, r.PriceRuleID = product, uuid.NewString() }); !errors.Is(err, dom.ErrConflict) {
		t.Errorf("the plan it already has: %v", err)
	}
}

func TestARefusedChangeLeavesTheLineAndGivesTheSIMBack(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	simID, _ := b.line()
	next, number := b.stock("PHYSICAL")
	pick := func(r *uc.Request) { r.NewSIMType, r.NewICCID = "PHYSICAL", number }
	verified := func() string {
		return b.one(`SELECT provider_verification FROM ordering.sim_records WHERE sim_id = $1`, next)
	}

	// The line's lock refused it: nothing was sent, so the SIM is as good as before.
	b.sendErr = &activation.GatewayError{HTTPStatus: 422, Code: activation.GatewayDeclined, Message: "nothing was sent: the lock is on"}
	a := b.step(b.must(b.ask(simID, dom.ChangeSIM, pick)), 0)
	if a.Status != dom.Refused || !strings.Contains(a.Note, "the lock is on") || b.state(simID) != "ACTIVATED" || b.state(next) != "INVENTORY" || verified() != "VERIFIED" {
		t.Fatalf("%+v: %s, %s %s", a, b.state(simID), b.state(next), verified())
	}
	// The carrier refused it: the SIM is checked again before anyone gets it.
	b.sendErr = nil
	a = b.step(b.must(b.ask(simID, dom.ChangeSIM, pick)), 0)
	b.status = activationdom.ProviderRejected
	if a = b.step(a, time.Minute); a.Status != dom.Refused || b.state(next) != "INVENTORY" || verified() != "UNVERIFIED" {
		t.Fatalf("%+v: %s %s", a, b.state(next), verified())
	}
	if got := b.events(a.ID); !slices.Equal(got, []string{dom.EventRequested, dom.EventRefused}) {
		t.Errorf("events %v", got)
	}
}

func TestAChangeIsNeverSentTwice(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	simID, _ := b.line()
	a := b.step(b.must(b.ask(simID, dom.Suspend)), 0)
	b.status = activationdom.ProviderNotSent // the gateway forgot it
	a = b.step(a, time.Minute)
	if a.Status != dom.NeedsAttention || len(b.sent) != 1 {
		t.Fatalf("%+v, sent %v", a, b.sent)
	}
}

func TestNoAnswerAsksAPersonAndAChangeNeverSentIsRefused(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	first, _ := b.line()
	a := b.step(b.must(b.ask(first, dom.Suspend)), 0)
	a = b.step(a, 31*time.Minute)
	if a.Status != dom.NeedsAttention || b.state(first) != "ACTIVATED" {
		t.Fatalf("%+v", a)
	}
	if a = b.step(a, time.Hour); len(b.events(a.ID)) != 2 {
		t.Errorf("asked twice: %v", b.events(a.ID))
	}
	b.readErr = errors.New("down")
	if _, err := b.Close(b.ctx, b.tenant, b.customer, a.ID, "looked", "agent-2"); !errors.Is(err, dom.ErrConflict) {
		t.Errorf("closed without knowing: %v", err)
	}
	b.readErr = nil
	if _, err := b.Close(b.ctx, b.tenant, uuid.NewString(), a.ID, "looked", "agent-2"); !errors.Is(err, dom.ErrNotFound) {
		t.Errorf("another customer's: %v", err)
	}
	closed := b.must(b.Close(b.ctx, b.tenant, b.customer, a.ID, "the carrier shows it active", "agent-2"))
	if closed.Status != dom.Refused || !strings.Contains(closed.Note, "the carrier shows it active") {
		t.Errorf("%+v", closed)
	}

	second, _ := b.line()
	b.status, b.sendErr = activationdom.ProviderNotSent, activation.ErrGatewayUnavailable
	a = b.step(b.must(b.ask(second, dom.Suspend)), 0)
	if a.Status != dom.Requested {
		t.Fatalf("%+v", a)
	}
	if a = b.step(a, 31*time.Minute); a.Status != dom.Refused {
		t.Fatalf("%+v", a)
	}

	// Closing reads once more: a change that did happen is recorded as done.
	third, _ := b.line()
	b.status, b.sendErr = activationdom.ProviderNotSent, nil
	a = b.step(b.step(b.must(b.ask(third, dom.Suspend)), 0), 31*time.Minute)
	b.status = activationdom.ProviderConfirmed
	if closed = b.must(b.Close(b.ctx, b.tenant, b.customer, a.ID, "gave up", "agent-2")); closed.Status != dom.Done || b.state(third) != "SUSPENDED" {
		t.Errorf("%+v", closed)
	}
}

// Not parallel: ProcessDue claims the due changes of every tenant.
func TestWhatIsNotAccepted(t *testing.T) {
	b := newBench(t)
	simID, _ := b.line()
	taken, number := b.stock("PHYSICAL")
	b.exec(`UPDATE ordering.sim_records SET provider_verification = 'UNVERIFIED' WHERE sim_id = $1`, taken)
	for name, c := range map[string]struct {
		kind string
		edit func(*uc.Request)
		want error
	}{
		"resume an active line":  {dom.Resume, func(*uc.Request) {}, dom.ErrConflict},
		"another customer":       {dom.Suspend, func(r *uc.Request) { r.CustomerID = uuid.NewString() }, dom.ErrNotFound},
		"another tenant":         {dom.Suspend, func(r *uc.Request) { r.TenantID = uuid.NewString() }, dom.ErrNotFound},
		"no reason":              {dom.Suspend, func(r *uc.Request) { r.Reason = " " }, dom.ErrInvalid},
		"no check":               {dom.Suspend, func(r *uc.Request) { r.CheckID = "" }, dom.ErrInvalid},
		"no kind":                {"PORT", func(*uc.Request) {}, dom.ErrInvalid},
		"card without number":    {dom.ChangeSIM, func(r *uc.Request) { r.NewSIMType = "PHYSICAL" }, dom.ErrInvalid},
		"SIM not checked":        {dom.ChangeSIM, func(r *uc.Request) { r.NewSIMType, r.NewICCID = "PHYSICAL", number }, activationdom.ErrSIMNotAvailable},
		"no eSIM in stock":       {dom.ChangeSIM, func(r *uc.Request) { r.NewSIMType = "ESIM" }, activationdom.ErrNoSIMAvailable},
		"plan without its price": {dom.ChangePlan, func(r *uc.Request) { r.ProductID = uuid.NewString() }, dom.ErrInvalid},
	} {
		if _, err := b.ask(simID, c.kind, c.edit); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	b.ledgerDown = true
	if _, err := b.ask(simID, dom.Suspend); !errors.Is(err, evidenceclient.ErrUnavailable) {
		t.Errorf("without evidence: %v", err)
	}
	b.ledgerDown = false

	key := func(r *uc.Request) { r.RequestKey = "same" }
	one, two := b.must(b.ask(simID, dom.Suspend, key)), b.must(b.ask(simID, dom.Suspend, key))
	if one.ID != two.ID {
		t.Error("a repeated request made a second change")
	}
	if _, err := b.ask(simID, dom.TurnOff, key); !errors.Is(err, dom.ErrConflict) {
		t.Errorf("a used key: %v", err)
	}
	if _, err := b.ask(simID, dom.TurnOff); !errors.Is(err, dom.ErrOpenAction) {
		t.Errorf("a second change at once: %v", err)
	}
	// The worker finds it; a ledger that is down when it is done is tried again.
	b.now = b.now.Add(time.Second)
	if n, err := b.ProcessDue(b.ctx, 100); err != nil || n == 0 {
		t.Fatalf("%d, %v", n, err)
	}
	b.status, b.ledgerDown = activationdom.ProviderConfirmed, true
	cur := b.must(b.Repo.Get(b.ctx, b.tenant, one.ID, false))
	if err := b.Advance(b.ctx, cur); err == nil || b.state(simID) != "ACTIVATED" {
		t.Errorf("recorded without evidence: %v", err)
	}
	b.ledgerDown = false
	if a := b.step(one, time.Minute); a.Status != dom.Done {
		t.Errorf("%+v", a)
	}
}

func TestUsageIsReadForTheCustomersOwnLineInService(t *testing.T) {
	b := newBench(t)
	simID, _ := b.line()
	u, err := b.Usage(b.ctx, b.tenant, b.customer, simID)
	if err != nil || len(u.Allowances) != 1 || u.Allowances[0].Category == "" {
		t.Fatalf("%+v, %v", u, err)
	}
	if _, err := b.Usage(b.ctx, b.tenant, uuid.NewString(), simID); !errors.Is(err, dom.ErrNotFound) {
		t.Errorf("another customer: %v", err)
	}
	b.exec(`UPDATE ordering.sim_records SET status = 'TERMINATED' WHERE sim_id = $1`, simID)
	if _, err := b.Usage(b.ctx, b.tenant, b.customer, simID); !errors.Is(err, dom.ErrNoUsage) {
		t.Errorf("a line that ended: %v", err)
	}
}

func TestDBANewNumberIsTakenFromTheCarriersRecord(t *testing.T) {
	b := newBench(t)
	simID, activationID := b.line()
	if _, err := b.ask(simID, dom.ChangeNumber); !errors.Is(err, dom.ErrInvalid) {
		t.Fatalf("no area: %v", err)
	}
	a := b.must(b.ask(simID, dom.ChangeNumber, func(r *uc.Request) { r.PostalCode = "10001" }))
	b.step(a, 0)
	// Confirmed, but the read names no number: our records must not change.
	b.status = activationdom.ProviderConfirmed
	now := b.must(b.Repo.Get(b.ctx, b.tenant, a.ID, false))
	if err := b.Advance(b.ctx, now); err == nil {
		t.Error("done without a number")
	}
	b.number = "2065550999"
	if a = b.step(a, time.Hour); a.Status != dom.Done || a.NewMSISDN != b.number {
		t.Fatalf("%+v", a)
	}
	if got := b.one(`SELECT msisdn || ' ' || status FROM ordering.sim_records WHERE sim_id = $1`, simID); got != "2065550999 ACTIVATED" {
		t.Errorf("SIM: %s", got)
	}
	if got := b.one(`SELECT msisdn FROM ordering.order_activations WHERE activation_id = $1`, activationID); got != b.number {
		t.Errorf("activation: %s", got)
	}
	// Billing may still file the line's plan under the number it had.
	l, err := b.Line(b.ctx, b.tenant, b.customer, simID)
	if err != nil || !slices.Contains(l.References, "2065550100") || !slices.Contains(l.References, b.number) {
		t.Errorf("references: %+v, %v", l, err)
	}
}

func TestDBAnESIMCodeIsShownOnlyOnRecord(t *testing.T) {
	b := newBench(t)
	simID, _ := b.line()
	ask := uc.CodeRequest{CheckID: uuid.NewString(), CheckMethod: "EMAIL_CODE", Actor: "agent-1"}
	if _, err := b.Usecase.ESIMCode(b.ctx, b.tenant, b.customer, simID, ask); !errors.Is(err, dom.ErrNoESIM) {
		t.Errorf("a SIM card: %v", err)
	}
	b.exec(`UPDATE ordering.sim_records SET sim_type = 'ESIM' WHERE sim_id = $1`, simID)
	if c, err := b.Usecase.ESIMCode(b.ctx, b.tenant, b.customer, simID, ask); err != nil || len(c.Image) == 0 {
		t.Errorf("%+v, %v", c, err)
	}
	if _, err := b.Usecase.ESIMCode(b.ctx, b.tenant, uuid.NewString(), simID, ask); !errors.Is(err, dom.ErrNotFound) {
		t.Errorf("another customer: %v", err)
	}
	b.ledgerDown = true
	if _, err := b.Usecase.ESIMCode(b.ctx, b.tenant, b.customer, simID, ask); !errors.Is(err, evidenceclient.ErrUnavailable) {
		t.Errorf("no evidence: %v", err)
	}
}
