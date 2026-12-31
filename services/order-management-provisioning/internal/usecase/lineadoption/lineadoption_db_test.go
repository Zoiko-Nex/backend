package lineadoption_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"

	dom "zoikonex/order-management-provisioning/internal/domain/lineadoption"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	"zoikonex/order-management-provisioning/internal/usecase/activation"
	uc "zoikonex/order-management-provisioning/internal/usecase/lineadoption"
)

const plan = "PLAN-A"

// bench is line adoption on a real database, with the carrier, the accounts,
// billing and the ledger faked. Needs INTEGRATION_TEST_DSN.
type bench struct {
	evidenceclient.NoOpClient
	*uc.Usecase
	t       *testing.T
	pool    *pgxpool.Pool
	ctx     context.Context
	who     uc.Who
	now     time.Time
	carrier map[string]uc.CarrierLine
	readErr error
	billed  []string
	product string
}

func (b *bench) Configured(string, string) bool { return true }

func (b *bench) ReadLine(_ context.Context, _, _, iccid string) (*uc.CarrierLine, error) {
	if b.readErr != nil {
		return nil, b.readErr
	}
	l, ok := b.carrier[iccid]
	if !ok {
		return &uc.CarrierLine{NotFound: true}, nil
	}
	return &l, nil
}

func (b *bench) AccountOwner(_ context.Context, _, _, id string) (*uc.Owner, error) {
	return &uc.Owner{AccountID: id, CustomerID: customer(id), Jurisdiction: "US-NY", Region: "us-east-1"}, nil
}

func customer(account string) string { return uuid.NewSHA1(uuid.Nil, []byte(account)).String() }

func (b *bench) PlanLines(context.Context, string) ([]string, error) { return b.billed, nil }

func (b *bench) Append(context.Context, *evidenceclient.AppendRequest) (*evidenceclient.AppendResponse, error) {
	return &evidenceclient.AppendResponse{EvidenceID: uuid.NewString()}, nil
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
	w := uc.Who{TenantID: uuid.NewString(), BrandID: uuid.NewString(), Actor: "agent"}
	b := &bench{t: t, pool: pool, ctx: context.Background(), who: w, now: time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC),
		carrier: map[string]uc.CarrierLine{}}
	b.Usecase = uc.New(uc.Deps{Repo: pgstore.NewLineAdoptionRepository(pool), Carrier: b, Accounts: b, Billing: b, Evidence: b,
		Outbox: pgstore.NewOutboxRepository(pool), Tx: pgstore.NewTxManager(pool), Now: func() time.Time { return b.now }})
	b.product = b.route(plan)
	return b
}

func (b *bench) route(plan string) string {
	id := uuid.NewString()
	b.exec(`INSERT INTO ordering.product_fulfilment_routes (tenant_id, brand_id, product_id, fulfilment_route, plan_reference, billing_reference)
		VALUES ($1,$2,$3,'API',$4,'B1')`, b.who.TenantID, b.who.BrandID, id, plan)
	return id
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

func (b *bench) must(d *uc.Detail, err error) *uc.Detail {
	b.t.Helper()
	if err != nil {
		b.t.Fatal(err)
	}
	return d
}

func (b *bench) refused(want error, _ *uc.Detail, err error) {
	b.t.Helper()
	if !errors.Is(err, want) {
		b.t.Fatalf("got %v, want %v", err, want)
	}
}

// line is a line the report and the carrier agree on.
func (b *bench) line(state string) dom.ReportLine {
	l := dom.ReportLine{ICCID: fmt.Sprintf("8901240%012d", rand.Int63n(1e12)), MSISDN: fmt.Sprintf("555%07d", rand.Int63n(1e7)), State: state,
		BillingCode: "B1", ActivationDate: "2024-03-05"}
	b.carrier[l.ICCID] = uc.CarrierLine{State: map[string]string{"ACTIVE": "ACTIVE", "SUSPEND": "SUSPENDED"}[state], MSISDNLast4: l.MSISDN[6:], PlanReference: plan}
	return l
}

func report(day, sha string, lines ...dom.ReportLine) uc.Report {
	r := uc.Report{SourceAccount: "1001", Lines: lines}
	r.LineReport.Path, r.LineReport.Date, r.LineReport.SHA256 = "reports/DSR.csv", day, strings.Repeat(sha, 64)
	return r
}

func (b *bench) reasons(d *uc.Detail, want ...string) {
	b.t.Helper()
	for i, r := range d.Lines {
		got := r.Outcome
		if r.Reason != "" {
			got = r.Reason
		}
		if got != want[i] {
			b.t.Errorf("line %d: %s, want %s", i+1, got, want[i])
		}
	}
	if d.AdoptActive+d.AdoptSuspended+d.AlreadyHeld+d.Deactivated+d.Exceptions != len(want) {
		b.t.Errorf("totals %+v do not cover %d lines", d.Batch, len(want))
	}
}

func ids(d *uc.Detail, rows ...int) (out []string) {
	for _, i := range rows {
		out = append(out, d.Lines[i].ID)
	}
	return out
}

func (b *bench) sim(l dom.ReportLine) string {
	return b.one(`SELECT status || ' ' || msisdn || ' ' || (assigned_customer_id IS NOT NULL) || ' ' || (deleted_at IS NOT NULL) FROM ordering.sim_records WHERE iccid = $1`, l.ICCID)
}

func TestAdoptLines(t *testing.T) {
	b := newBench(t)
	on, off, gone, strange := b.line("ACTIVE"), b.line("SUSPEND"), b.line("DEACTIVATED"), b.line("PORTING")
	missing, differs, noPlan := b.line("ACTIVE"), b.line("ACTIVE"), b.line("ACTIVE")
	delete(b.carrier, missing.ICCID)
	b.carrier[differs.ICCID] = uc.CarrierLine{State: "SUSPENDED", MSISDNLast4: differs.MSISDN[6:], PlanReference: plan}
	b.carrier[noPlan.ICCID] = uc.CarrierLine{State: "ACTIVE", MSISDNLast4: noPlan.MSISDN[6:]}
	r := report("2026-12-30", "a", on, off, gone, strange, missing, differs, noPlan)

	d := b.must(b.Stage(b.ctx, b.who, r))
	b.reasons(d, dom.NotChecked, dom.NotChecked, dom.Deactivated, dom.UnknownState, dom.NotChecked, dom.NotChecked, dom.NotChecked)
	if d.ToCheck != 5 {
		t.Fatalf("to check: %d", d.ToCheck)
	}
	b.readErr = errors.New("down")
	if _, err := b.Check(b.ctx, b.who, d.ID, ""); err == nil {
		t.Fatal("a carrier that cannot be read must be reported")
	}
	b.readErr = nil
	d = b.must(b.Check(b.ctx, b.who, d.ID, ""))
	b.reasons(d, dom.SIMTypeUnknown, dom.SIMTypeUnknown, dom.Deactivated, dom.UnknownState, dom.NotAtCarrier, dom.CarrierDiffers, dom.PlanNotRegistered)
	if d.ToCheck != 0 || d.Lines[0].ProductID != b.product {
		t.Fatalf("to check %d, plan %q", d.ToCheck, d.Lines[0].ProductID)
	}

	account := uuid.NewString()
	d = b.must(b.SetLines(b.ctx, b.who, d.ID, uc.Set{RowIDs: ids(d, 0, 1), SIMType: "ESIM"}))
	b.reasons(d, dom.OwnerMissing, dom.OwnerMissing, dom.Deactivated, dom.UnknownState, dom.NotAtCarrier, dom.CarrierDiffers, dom.PlanNotRegistered)
	d = b.must(b.SetLines(b.ctx, b.who, d.ID, uc.Set{RowIDs: ids(d, 0, 1), AccountID: account}))
	_, err := b.Adopt(b.ctx, b.who, d.ID, d.Version, "go")
	b.refused(dom.ErrConflict, nil, err)
	_, err = b.SetLines(b.ctx, b.who, d.ID, uc.Set{RowIDs: ids(d, 0), Answer: "not needed"})
	b.refused(dom.ErrConflict, nil, err)
	d = b.must(b.SetLines(b.ctx, b.who, d.ID, uc.Set{RowIDs: ids(d, 3, 4, 5, 6), Answer: "left out, asked the carrier"}))
	_, err = b.Adopt(b.ctx, b.who, d.ID, d.Version-1, "go")
	b.refused(dom.ErrStale, nil, err)

	// Another brand cannot see the batch.
	_, err = b.Get(b.ctx, uc.Who{TenantID: b.who.TenantID, BrandID: uuid.NewString()}, d.ID)
	b.refused(dom.ErrNotFound, nil, err)

	b.now = b.now.Add(25 * time.Hour)
	_, err = b.Adopt(b.ctx, b.who, d.ID, d.Version, "go")
	b.refused(dom.ErrConflict, nil, err) // read at the carrier too long ago
	b.now = b.now.Add(-25 * time.Hour)

	d = b.must(b.Adopt(b.ctx, b.who, d.ID, d.Version, "checked with the owner"))
	if d.Status != dom.Adopted || d.AdoptActive != 1 || d.AdoptSuspended != 1 || d.Deactivated != 1 || d.Exceptions != 4 {
		t.Fatalf("adopted: %+v", d.Batch)
	}
	if got := b.sim(on) + " / " + b.sim(off); got != "ACTIVATED "+on.MSISDN+" true false / SUSPENDED "+off.MSISDN+" true false" {
		t.Errorf("SIMs: %s", got)
	}
	if got := b.one(`SELECT count(*) || ' ' || min(activated_on)::text || ' ' || (min(customer_id::text) = $2) FROM ordering.adopted_lines WHERE batch_id = $1`, d.ID, customer(account)); got != "2 2024-03-05 true" {
		t.Errorf("adopted lines: %s", got)
	}
	if got := b.one(`SELECT count(*)::text FROM ordering.sim_records WHERE tenant_id = $1`, b.who.TenantID); got != "2" {
		t.Errorf("SIMs recorded: %s", got)
	}
	// Nothing that makes a charge or a customer message is told.
	if got := b.one(`SELECT string_agg(DISTINCT event_type, ',' ORDER BY event_type) FROM ordering.outbox WHERE payload_json::text LIKE '%' || $1::text || '%'`, b.who.TenantID); got != "ordering.line.adopted.v1,ordering.line_adoption.adopted.v1,ordering.line_adoption.staged.v1" {
		t.Errorf("events: %s", got)
	}

	// The live-line list and the customer page know the lines.
	lines, err := pgstore.NewActivationRepository(b.pool).(activation.ActiveLister).ListActive(b.ctx, b.who.TenantID, "", 10)
	if err != nil || len(lines) != 2 || lines[0].PlanReference != plan || lines[0].ICCID == "" || lines[0].ConfirmedAt == nil {
		t.Fatalf("live lines: %+v %v", lines, err)
	}
	if rest, err := pgstore.NewActivationRepository(b.pool).(activation.ActiveLister).ListActive(b.ctx, b.who.TenantID, lines[0].ActivationID, 10); err != nil || len(rest) != 1 {
		t.Fatalf("second page: %d %v", len(rest), err)
	}
	simID := b.one(`SELECT sim_id::text FROM ordering.sim_records WHERE iccid = $1`, on.ICCID)
	l, err := pgstore.NewLineActionRepository(b.pool).Line(b.ctx, b.who.TenantID, customer(account), simID, false)
	if err != nil || l.ProductID != b.product || l.PlanReference != plan {
		t.Fatalf("line: %+v %v", l, err)
	}

	// Compare again after: the next report finds the lines as we hold them.
	r.LineReport.Date, r.LineReport.SHA256 = "2026-12-31", strings.Repeat("b", 64)
	r.Lines[1].State = "ACTIVE"
	next := b.must(b.Stage(b.ctx, b.who, r))
	b.reasons(next, dom.AlreadyHeld, dom.StateDiffers, dom.Deactivated, dom.UnknownState, dom.NotChecked, dom.NotChecked, dom.NotChecked)
	if *next.LinesChanged != 1 || *next.LinesNew != 0 || *next.LinesGone != 0 || next.NotOnReport != 0 || next.Lines[3].Open {
		t.Errorf("compared: %+v", next.Batch)
	}
	_ = b.must(b.Reject(b.ctx, b.who, next.ID, next.Version, "comparison only"))

	// Undo is refused once billing began, then takes everything back out.
	b.billed = []string{simID}
	_, err = b.Undo(b.ctx, b.who, d.ID, d.Version, "wrong owner")
	b.refused(dom.ErrConflict, nil, err)
	b.billed = nil
	d = b.must(b.Undo(b.ctx, b.who, d.ID, d.Version, "wrong owner"))
	if got := b.sim(on); d.Status != dom.Undone || got != "INVENTORY  false true" {
		t.Errorf("undone: %s, SIM %s", d.Status, got)
	}

	// And the same lines can be recorded again, on the same SIM records.
	r.Lines = []dom.ReportLine{on}
	r.LineReport.SHA256 = strings.Repeat("c", 64)
	d = b.must(b.Stage(b.ctx, b.who, r))
	if d.Lines[0].SIMType != "ESIM" || d.Lines[0].AccountID != account {
		t.Errorf("what staff said was lost: %+v", d.Lines[0])
	}
}

func TestStageLines(t *testing.T) {
	b := newBench(t)
	twice, bad, stock, other, busy := b.line("ACTIVE"), b.line("ACTIVE"), b.line("ACTIVE"), b.line("ACTIVE"), b.line("ACTIVE")
	bad.ICCID = "12"
	b.exec(`INSERT INTO ordering.sim_records (tenant_id, brand_id, iccid, sim_type, status) VALUES ($1,$2,$3,'PHYSICAL','INVENTORY')`, b.who.TenantID, b.who.BrandID, stock.ICCID)
	b.exec(`INSERT INTO ordering.sim_records (tenant_id, brand_id, iccid, sim_type, status, msisdn) VALUES ($1,$2,$3,'PHYSICAL','ACTIVATED',$4)`,
		uuid.NewString(), uuid.NewString(), b.line("ACTIVE").ICCID, "1"+other.MSISDN)
	b.exec(`INSERT INTO ordering.sim_records (tenant_id, brand_id, iccid, sim_type, status, msisdn) VALUES ($1,$2,$3,'PHYSICAL','ACTIVATED',$4)`,
		b.who.TenantID, b.who.BrandID, b.line("ACTIVE").ICCID, busy.MSISDN)
	r := report("2026-12-29", "d", twice, twice, bad, stock, other, busy)
	d := b.must(b.Stage(b.ctx, b.who, r))
	b.reasons(d, dom.Repeated, dom.Repeated, dom.InvalidSIM, dom.NotChecked, dom.OtherTenant, dom.NumberInUse)
	if d.NotOnReport != 1 {
		t.Errorf("not on report: %d", d.NotOnReport)
	}
	if again := b.must(b.Stage(b.ctx, b.who, r)); again.ID != d.ID {
		t.Error("the same report was staged twice")
	}

	// Two plans of ours share the carrier's plan: a person chooses.
	second := b.route(plan)
	d = b.must(b.Check(b.ctx, b.who, d.ID, ""))
	b.reasons(d, dom.Repeated, dom.Repeated, dom.InvalidSIM, dom.PlanNotChosen, dom.OtherTenant, dom.NumberInUse)
	_, err := b.SetLines(b.ctx, b.who, d.ID, uc.Set{RowIDs: ids(d, 3), ProductID: uuid.NewString()})
	b.refused(dom.ErrConflict, nil, err)
	d = b.must(b.SetLines(b.ctx, b.who, d.ID, uc.Set{RowIDs: ids(d, 3), ProductID: second, SIMType: "PHYSICAL", AccountID: uuid.NewString()}))
	d = b.must(b.SetLines(b.ctx, b.who, d.ID, uc.Set{RowIDs: ids(d, 0, 1, 2, 4, 5), Answer: "left out"}))

	// A newer report takes its place and keeps what was said.
	r.LineReport.Date, r.LineReport.SHA256 = "2026-12-30", strings.Repeat("e", 64)
	next := b.must(b.Stage(b.ctx, b.who, r))
	if next.Lines[3].SIMType != "PHYSICAL" || next.Lines[3].AccountID == "" || next.Lines[0].Open {
		t.Errorf("carried over: %+v", next.Lines[3])
	}
	old := b.must(b.Get(b.ctx, b.who, d.ID))
	if old.Status != dom.Replaced {
		t.Errorf("old report: %s", old.Status)
	}
	next = b.must(b.Check(b.ctx, b.who, next.ID, ""))
	next = b.must(b.Adopt(b.ctx, b.who, next.ID, next.Version, "go"))
	if got := b.sim(stock); got != "ACTIVATED "+stock.MSISDN+" true false" {
		t.Errorf("the SIM from stock: %s", got)
	}
	if got := b.one(`SELECT product_id::text FROM ordering.adopted_lines WHERE batch_id = $1`, next.ID); got != second {
		t.Errorf("plan %s, want %s", got, second)
	}

	_, err = b.Stage(b.ctx, b.who, report("2026-12-27", "f", stock))
	b.refused(dom.ErrConflict, nil, err)
	_, err = b.Stage(b.ctx, b.who, report("2027-01-03", "f", stock))
	b.refused(dom.ErrInvalid, nil, err)
}
