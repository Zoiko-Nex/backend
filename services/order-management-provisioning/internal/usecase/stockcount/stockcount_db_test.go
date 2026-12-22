//go:build integration

package stockcount

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/order-management-provisioning/internal/domain/activation"
	"zoikonex/order-management-provisioning/internal/domain/outbox"
	dom "zoikonex/order-management-provisioning/internal/domain/stockcount"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
)

// Physical stock counts against PostgreSQL (migration 000013) and the real
// SIM reservation. Runs in the OMP PostgreSQL CI job (OMP_INTEGRATION_DSN,
// -tags integration), which fails on a skip. Synthetic ICCIDs only.

func dbPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("OMP_INTEGRATION_DSN")
	if dsn == "" {
		t.Skip("OMP_INTEGRATION_DSN not set")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func newUC(pool *pgxpool.Pool) *Usecase {
	return New(Deps{Repo: pgstore.NewStockCountRepository(pool), Outbox: pgstore.NewOutboxRepository(pool),
		Tx: pgstore.NewRepeatableReadTxManager(pool)})
}

// iccids hands out synthetic ICCIDs (20 digits) no other test uses.
type iccids struct {
	prefix string
	n      int
}

func newICCIDs() *iccids       { return &iccids{prefix: fmt.Sprintf("89012401%08d", rand.Intn(100000000))} }
func (g *iccids) next() string { g.n++; return fmt.Sprintf("%s%04d", g.prefix, g.n) }

type sim struct {
	iccid, simType, status, verification, custody, location string
	orderID, provisioningID                                 *string
	deleted                                                 bool
}

func addSIM(t *testing.T, pool *pgxpool.Pool, tenant, brand string, s sim) string {
	t.Helper()
	def := func(v, d string) string {
		if v == "" {
			return d
		}
		return v
	}
	var id string
	err := pool.QueryRow(context.Background(), `INSERT INTO ordering.sim_records (tenant_id, brand_id, iccid, sim_type,
		status, provider_verification, custody_state, custody_location, order_id, provisioning_id, deleted_at)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9::uuid, $10::uuid, CASE WHEN $11 THEN NOW() END)
		RETURNING sim_id::text`, tenant, brand, s.iccid, def(s.simType, "PHYSICAL"), def(s.status, "INVENTORY"),
		def(s.verification, "VERIFIED"), def(s.custody, "UNRECORDED"), s.location, s.orderID, s.provisioningID, s.deleted).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func submission(ref, location string, ids ...string) dom.Submission {
	return dom.Submission{CountReference: ref, LocationCode: location, CountedBy: "counter-1",
		CountedAt: time.Now().Add(-time.Hour), DeclaredTotal: len(ids), ICCIDs: ids}
}

func spaced(s string) string {
	var parts []string
	for len(s) > 4 {
		parts, s = append(parts, s[:4]), s[4:]
	}
	return strings.Join(append(parts, s), " ")
}

func allFindings(t *testing.T, u *Usecase, tenant, brand, countID string) map[string][]dom.Finding {
	t.Helper()
	f, err := u.Findings(context.Background(), tenant, brand, countID, "", "", 1000, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]dom.Finding{}
	for _, x := range f {
		out[x.Category] = append(out[x.Category], x)
	}
	return out
}

func iccidsOf(fs []dom.Finding) map[string]bool {
	m := map[string]bool{}
	for _, f := range fs {
		m[f.ICCID] = true
	}
	return m
}

// Every finding category, from one count of location WH-A.
func TestIntegrationStockCountProducesEveryFindingCategory(t *testing.T) {
	pool := dbPool(t)
	ctx := context.Background()
	u := newUC(pool)
	tenant, brand, otherBrand, otherTenant := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	g := newICCIDs()
	order, prov := uuid.NewString(), uuid.NewString()
	ok, missing, unverified, otherLoc, esim, esimInStock := g.next(), g.next(), g.next(), g.next(), g.next(), g.next()
	unrecorded, lostAssigned, retiredLinked, lostFree, deletedInStock, deletedCounted := g.next(), g.next(), g.next(), g.next(), g.next(), g.next()
	unknown, siblings, foreign, formatted := g.next(), g.next(), g.next(), g.next()

	addSIM(t, pool, tenant, brand, sim{iccid: ok, custody: "IN_STOCK", location: " wh-a "}) // same code, other spelling
	missingID := addSIM(t, pool, tenant, brand, sim{iccid: missing, custody: "IN_STOCK", location: "WH-A"})
	unverifiedID := addSIM(t, pool, tenant, brand, sim{iccid: unverified, verification: "UNVERIFIED", custody: "IN_STOCK", location: "WH-A"})
	addSIM(t, pool, tenant, brand, sim{iccid: otherLoc, custody: "IN_STOCK", location: "WH-B"})
	addSIM(t, pool, tenant, brand, sim{iccid: esim, simType: "ESIM"})
	addSIM(t, pool, tenant, brand, sim{iccid: esimInStock, simType: "ESIM", custody: "IN_STOCK", location: "WH-A"})
	addSIM(t, pool, tenant, brand, sim{iccid: unrecorded})
	addSIM(t, pool, tenant, brand, sim{iccid: lostAssigned, status: "ASSIGNED", custody: "LOST", orderID: &order})
	addSIM(t, pool, tenant, brand, sim{iccid: retiredLinked, custody: "RETIRED", provisioningID: &prov})
	addSIM(t, pool, tenant, brand, sim{iccid: lostFree, custody: "LOST"})
	addSIM(t, pool, tenant, brand, sim{iccid: deletedInStock, custody: "IN_STOCK", location: "WH-A", deleted: true})
	addSIM(t, pool, tenant, brand, sim{iccid: deletedCounted, custody: "IN_STOCK", location: "WH-A", deleted: true})
	addSIM(t, pool, tenant, otherBrand, sim{iccid: siblings, custody: "IN_STOCK", location: "WH-A"})
	addSIM(t, pool, otherTenant, brand, sim{iccid: foreign, custody: "IN_STOCK", location: "WH-A"})
	addSIM(t, pool, tenant, brand, sim{iccid: spaced(formatted[:10]) + "-" + formatted[10:], custody: "IN_STOCK", location: "WH-A"})

	lines := []string{
		ok, unverified, otherLoc, esim, unrecorded, deletedCounted, unknown, siblings, foreign, // 1-9
		"not-an-iccid", // 10: INVALID
		spaced(ok),     // 11: DUPLICATE of line 1, written with spaces
		formatted,      // 12: plain digits for a SIM stored with spaces and a dash
	}
	c, replay, err := u.Submit(ctx, tenant, brand, "ops@test", submission("count-all", "wh-a", lines...))
	if err != nil || replay {
		t.Fatalf("submit: %v replay %v", err, replay)
	}
	if c.LocationCode != "WH-A" || c.Totals != (dom.Totals{LineCount: 12, ValidLines: 10, InvalidLines: 1, DuplicateLines: 1, DistinctICCIDs: 10}) {
		t.Fatalf("count %+v", c)
	}
	want := map[string]int{dom.InvalidICCID: 1, dom.DuplicateInCount: 1, dom.CountedNotRegistered: 4,
		dom.CountedCustodyMismatch: 3, dom.RegisteredNotCounted: 1, dom.InStockNotVerified: 1, dom.LostOrRetiredAssigned: 2}
	for k, n := range want {
		if c.Findings[k] != n {
			t.Errorf("%s: %d findings, want %d (all %v)", k, c.Findings[k], n, c.Findings)
		}
	}

	f := allFindings(t, u, tenant, brand, c.CountID)
	for k, n := range want {
		if len(f[k]) != n {
			t.Errorf("%s: %d stored findings, want %d", k, len(f[k]), n)
		}
	}
	if x := f[dom.InvalidICCID]; len(x) == 1 && (x[0].ICCID != "not-an-iccid" || x[0].LineNumbers[0] != 10) {
		t.Errorf("invalid %+v", x[0])
	}
	if x := f[dom.DuplicateInCount]; len(x) == 1 && (x[0].ICCID != ok || fmt.Sprint(x[0].LineNumbers) != "[1 11]") {
		t.Errorf("duplicate %+v", x[0])
	}
	if got := iccidsOf(f[dom.CountedNotRegistered]); !got[unknown] || !got[siblings] || !got[foreign] || !got[deletedCounted] {
		t.Errorf("not registered %v", got)
	}
	if got := iccidsOf(f[dom.CountedCustodyMismatch]); !got[otherLoc] || !got[esim] || !got[unrecorded] {
		t.Errorf("mismatch %v", got)
	}
	if x := f[dom.RegisteredNotCounted]; len(x) == 1 && (x[0].ICCID != missing || *x[0].SIMID != missingID ||
		x[0].Observed.CustodyState != "IN_STOCK" || x[0].Observed.CustodyLocation != "WH-A") {
		t.Errorf("not counted %+v", x[0])
	}
	if x := f[dom.InStockNotVerified]; len(x) == 1 && (*x[0].SIMID != unverifiedID || x[0].Observed.ProviderVerification != "UNVERIFIED" ||
		fmt.Sprint(x[0].LineNumbers) != "[2]") {
		t.Errorf("not verified %+v", x[0])
	}
	if got := iccidsOf(f[dom.LostOrRetiredAssigned]); !got[lostAssigned] || !got[retiredLinked] || got[lostFree] {
		t.Errorf("lost/retired assigned %v", got)
	}
	for _, x := range f[dom.LostOrRetiredAssigned] {
		if x.Scope != dom.ScopeBrand || x.Observed == nil || !x.Observed.Assigned {
			t.Errorf("lost/retired finding %+v", x)
		}
	}
	for _, x := range f[dom.CountedCustodyMismatch] {
		if x.ICCID == esim && (x.Observed.SIMType != "ESIM" || x.Observed.CustodyState != "UNRECORDED") {
			t.Errorf("eSIM mismatch %+v", x.Observed)
		}
	}

	ln, err := u.Lines(ctx, tenant, brand, c.CountID, "", 100, 0)
	if err != nil || len(ln) != 12 || ln[9].Outcome != dom.LineInvalid || ln[10].Outcome != dom.LineDuplicate ||
		ln[10].ICCID != ok || ln[10].SubmittedICCID != spaced(ok) || ln[11].Outcome != dom.LineValid {
		t.Fatalf("lines %+v %v", ln, err)
	}
	if dup, err := u.Lines(ctx, tenant, brand, c.CountID, dom.LineDuplicate, 100, 0); err != nil || len(dup) != 1 {
		t.Fatalf("duplicate lines %+v %v", dup, err)
	}
}

// An ICCID nobody holds, one held by another brand of the tenant and one held
// by another tenant give the same finding: nothing tells the holder.
func TestIntegrationStockCountNeverRevealsAnotherHolder(t *testing.T) {
	pool := dbPool(t)
	u := newUC(pool)
	tenant, brand := uuid.NewString(), uuid.NewString()
	g := newICCIDs()
	unknown, sibling, foreign := g.next(), g.next(), g.next()
	addSIM(t, pool, tenant, uuid.NewString(), sim{iccid: sibling, custody: "IN_STOCK", location: "WH-A"})
	addSIM(t, pool, uuid.NewString(), brand, sim{iccid: foreign, custody: "IN_STOCK", location: "WH-A"})
	c, _, err := u.Submit(context.Background(), tenant, brand, "ops", submission("count-holders", "WH-A", unknown, sibling, foreign))
	if err != nil {
		t.Fatal(err)
	}
	f := allFindings(t, u, tenant, brand, c.CountID)[dom.CountedNotRegistered]
	if len(f) != 3 || c.Findings[dom.CountedNotRegistered] != 3 || c.Findings[dom.CountedCustodyMismatch] != 0 {
		t.Fatalf("findings %+v %v", f, c.Findings)
	}
	shape := func(x dom.Finding) string {
		x.FindingID, x.ICCID, x.LineNumbers = "", "", nil
		b, _ := json.Marshal(x)
		return string(b)
	}
	for _, x := range f[1:] {
		if shape(x) != shape(f[0]) {
			t.Fatalf("findings differ beyond the ICCID: %s vs %s", shape(x), shape(f[0]))
		}
	}
}

// Counts, lines and findings are read only by their own tenant and brand.
func TestIntegrationStockCountIsTenantAndBrandScoped(t *testing.T) {
	pool := dbPool(t)
	ctx := context.Background()
	u := newUC(pool)
	tenant, brand := uuid.NewString(), uuid.NewString()
	g := newICCIDs()
	c, _, err := u.Submit(ctx, tenant, brand, "ops", submission("count-scope", "WH-A", g.next(), "bad"))
	if err != nil {
		t.Fatal(err)
	}
	for name, scope := range map[string][2]string{
		"another brand":  {tenant, uuid.NewString()},
		"another tenant": {uuid.NewString(), brand},
	} {
		if _, err := u.Get(ctx, scope[0], scope[1], c.CountID); !errors.Is(err, dom.ErrNotFound) {
			t.Errorf("%s read the count: %v", name, err)
		}
		if _, err := u.Lines(ctx, scope[0], scope[1], c.CountID, "", 10, 0); !errors.Is(err, dom.ErrNotFound) {
			t.Errorf("%s read the lines: %v", name, err)
		}
		if _, err := u.Findings(ctx, scope[0], scope[1], c.CountID, "", "", 10, 0); !errors.Is(err, dom.ErrNotFound) {
			t.Errorf("%s read the findings: %v", name, err)
		}
		if l, err := u.List(ctx, scope[0], scope[1], "", 50, 0); err != nil || len(l) != 0 {
			t.Errorf("%s listed %d counts: %v", name, len(l), err)
		}
		// Reading the rows directly with the other scope finds nothing either.
		repo := pgstore.NewStockCountRepository(pool)
		if l, err := repo.Lines(ctx, scope[0], scope[1], c.CountID, "", 10, 0); err != nil || len(l) != 0 {
			t.Errorf("%s repository lines %d %v", name, len(l), err)
		}
		if f, err := repo.Findings(ctx, scope[0], scope[1], c.CountID, "", "", 10, 0); err != nil || len(f) != 0 {
			t.Errorf("%s repository findings %d %v", name, len(f), err)
		}
	}
	if l, err := u.List(ctx, tenant, brand, "wh-a", 50, 0); err != nil || len(l) != 1 || l[0].CountID != c.CountID {
		t.Fatalf("own list %+v %v", l, err)
	}
	if _, err := u.Get(ctx, tenant, "", c.CountID); !errors.Is(err, dom.ErrBrandRequired) {
		t.Fatalf("no brand: %v", err)
	}
}

// The same reference and payload return the stored count, even submitted
// concurrently; another payload under the reference is refused.
func TestIntegrationStockCountReplayAndReferenceConflict(t *testing.T) {
	pool := dbPool(t)
	ctx := context.Background()
	u := newUC(pool)
	tenant, brand := uuid.NewString(), uuid.NewString()
	g := newICCIDs()
	a, b := g.next(), g.next()
	s := submission("count-replay", "WH-A", a, b)

	var wg sync.WaitGroup
	ids, errs := make([]string, 4), make([]error, 4)
	for i := range ids {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c, _, err := u.Submit(ctx, tenant, brand, "ops", s)
			if err == nil {
				ids[i] = c.CountID
			}
			errs[i] = err
		}(i)
	}
	wg.Wait()
	for i := range ids {
		if errs[i] != nil || ids[i] != ids[0] {
			t.Fatalf("concurrent identical submissions: %v %v", ids, errs)
		}
	}
	c, replay, err := u.Submit(ctx, tenant, brand, "ops", s)
	if err != nil || !replay || c.CountID != ids[0] {
		t.Fatalf("replay %+v %v %v", c, replay, err)
	}
	changed := s
	changed.ICCIDs = []string{a, g.next()}
	if _, _, err := u.Submit(ctx, tenant, brand, "ops", changed); !errors.Is(err, dom.ErrReferenceConflict) {
		t.Fatalf("changed payload: %v; want ErrReferenceConflict", err)
	}
	var counts, events int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM ordering.sim_stock_counts WHERE tenant_id = $1::uuid AND brand_id = $2::uuid`,
		tenant, brand).Scan(&counts); err != nil {
		t.Fatal(err)
	}
	var payload string
	if err := pool.QueryRow(ctx, `SELECT count(*), max(payload_json::text) FROM ordering.outbox WHERE aggregate_id = $1 AND event_type = $2`,
		ids[0], EventReconciled).Scan(&events, &payload); err != nil {
		t.Fatal(err)
	}
	if counts != 1 || events != 1 {
		t.Fatalf("%d counts, %d events; want one of each", counts, events)
	}
	for _, iccid := range []string{a, b} {
		if strings.Contains(payload, iccid) {
			t.Fatalf("the event carries an ICCID: %s", payload)
		}
	}
	var env struct {
		Payload struct {
			CountID      string         `json:"count_id"`
			LocationCode string         `json:"location_code"`
			Findings     map[string]int `json:"findings"`
			Totals       dom.Totals     `json:"totals"`
		} `json:"payload"`
	}
	if err := json.Unmarshal([]byte(payload), &env); err != nil || env.Payload.CountID != ids[0] || env.Payload.LocationCode != "WH-A" ||
		env.Payload.Findings[dom.CountedNotRegistered] != 2 || env.Payload.Totals.LineCount != 2 {
		t.Fatalf("event payload %s %v", payload, err)
	}
}

// UPDATE, DELETE and TRUNCATE on the three count tables are refused by the
// database itself.
func TestIntegrationStockCountTablesAreImmutable(t *testing.T) {
	pool := dbPool(t)
	ctx := context.Background()
	u := newUC(pool)
	tenant, brand := uuid.NewString(), uuid.NewString()
	g := newICCIDs()
	c, _, err := u.Submit(ctx, tenant, brand, "ops", submission("count-immutable", "WH-A", g.next(), "bad"))
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`UPDATE ordering.sim_stock_counts SET counted_by = 'x' WHERE count_id = $1::uuid`,
		`UPDATE ordering.sim_stock_counts SET deleted_at = NOW() WHERE count_id = $1::uuid`,
		`DELETE FROM ordering.sim_stock_counts WHERE count_id = $1::uuid`,
		`UPDATE ordering.sim_stock_count_lines SET outcome = 'VALID' WHERE count_id = $1::uuid`,
		`DELETE FROM ordering.sim_stock_count_lines WHERE count_id = $1::uuid`,
		`UPDATE ordering.sim_stock_count_findings SET category = 'INVALID_ICCID' WHERE count_id = $1::uuid`,
		`DELETE FROM ordering.sim_stock_count_findings WHERE count_id = $1::uuid`,
	} {
		_, err := pool.Exec(ctx, stmt, c.CountID)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "23001" {
			t.Errorf("%s: %v; want restrict_violation", stmt, err)
		}
	}
	for _, table := range []string{"sim_stock_count_findings", "sim_stock_count_lines", "sim_stock_counts"} {
		// Rolled back whatever happens, so a broken trigger cannot empty the table.
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		_, err = tx.Exec(ctx, `TRUNCATE ordering.`+table+` CASCADE`)
		_ = tx.Rollback(ctx)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "23001" {
			t.Errorf("TRUNCATE %s: %v; want restrict_violation", table, err)
		}
	}
	got, err := u.Get(ctx, tenant, brand, c.CountID)
	if err != nil || got.CountedBy != "counter-1" || got.Totals.LineCount != 2 {
		t.Fatalf("count after refused changes %+v %v", got, err)
	}
	if l, _ := u.Lines(ctx, tenant, brand, c.CountID, "", 10, 0); len(l) != 2 {
		t.Fatalf("lines after refused changes: %d", len(l))
	}
}

func snapshot(t *testing.T, pool *pgxpool.Pool, tenant string) string {
	t.Helper()
	var s string
	if err := pool.QueryRow(context.Background(), `SELECT
		COALESCE((SELECT md5(string_agg(to_jsonb(s)::text, '|' ORDER BY sim_id)) FROM ordering.sim_records s WHERE tenant_id = $1::uuid), '') || ':' ||
		COALESCE((SELECT md5(string_agg(to_jsonb(e)::text, '|' ORDER BY event_id)) FROM ordering.sim_custody_events e WHERE tenant_id = $1::uuid), '')`,
		tenant).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func reserve(pool *pgxpool.Pool, tenant, brand, iccid string) (*activation.ReservedSIM, error) {
	return pgstore.NewActivationRepository(pool).ReserveSIM(context.Background(), activation.SIMReservation{
		TenantID: tenant, BrandID: brand, SIMType: "PHYSICAL", ICCID: iccid, OrderID: uuid.NewString(),
		ProvisioningID: uuid.NewString(), CustomerID: uuid.NewString(), AccountID: uuid.NewString(), Actor: "test"})
}

// A count changes no SIM and no custody history, and reservation eligibility
// stays as it was: a VERIFIED UNRECORDED SIM is still reservable; LOST and
// RETIRED SIMs are still not.
func TestIntegrationStockCountChangesNoSIMOrCustody(t *testing.T) {
	pool := dbPool(t)
	ctx := context.Background()
	u := newUC(pool)
	tenant, brand := uuid.NewString(), uuid.NewString()
	g := newICCIDs()
	unrecorded, lost, retired, inStock, missing := g.next(), g.next(), g.next(), g.next(), g.next()
	addSIM(t, pool, tenant, brand, sim{iccid: unrecorded})
	addSIM(t, pool, tenant, brand, sim{iccid: lost, custody: "LOST"})
	addSIM(t, pool, tenant, brand, sim{iccid: retired, custody: "RETIRED"})
	addSIM(t, pool, tenant, brand, sim{iccid: inStock, custody: "IN_STOCK", location: "WH-A", verification: "UNVERIFIED"})
	addSIM(t, pool, tenant, brand, sim{iccid: missing, custody: "IN_STOCK", location: "WH-A"})
	if _, err := pool.Exec(ctx, `INSERT INTO ordering.sim_custody_events (tenant_id, brand_id, sim_id, iccid, from_state,
		to_state, reason, created_by) SELECT tenant_id, brand_id, sim_id, iccid, 'UNRECORDED', custody_state, 'seed', 'test'
		FROM ordering.sim_records WHERE tenant_id = $1::uuid AND custody_state <> 'UNRECORDED'`, tenant); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, pool, tenant)
	c, _, err := u.Submit(ctx, tenant, brand, "ops", submission("count-readonly", "WH-A", unrecorded, lost, retired, inStock, g.next()))
	if err != nil {
		t.Fatal(err)
	}
	if c.Findings[dom.RegisteredNotCounted] != 1 || c.Findings[dom.CountedCustodyMismatch] != 3 || c.Findings[dom.InStockNotVerified] != 1 {
		t.Fatalf("findings %v", c.Findings)
	}
	if after := snapshot(t, pool, tenant); after != before {
		t.Fatal("the count changed sim_records or sim_custody_events")
	}
	for _, iccid := range []string{lost, retired} {
		if _, err := reserve(pool, tenant, brand, iccid); !errors.Is(err, activation.ErrSIMNotAvailable) {
			t.Fatalf("a LOST/RETIRED SIM was reserved after the count: %v", err)
		}
	}
	if got, err := reserve(pool, tenant, brand, unrecorded); err != nil || got.ICCID != unrecorded {
		t.Fatalf("a VERIFIED UNRECORDED SIM is no longer reservable: %+v %v", got, err)
	}
}

// gateOutbox holds the count's transaction open, after the reconciliation
// statement has run, until released.
type gateOutbox struct {
	outbox.OutboxRepository
	entered, release chan struct{}
}

func (g *gateOutbox) Create(ctx context.Context, m *outbox.Outbox) error {
	close(g.entered)
	<-g.release
	return g.OutboxRepository.Create(ctx, m)
}

// A reservation made while a count's transaction is open neither waits nor
// is changed, and the count keeps the snapshot it read.
func TestIntegrationStockCountDoesNotBlockReservations(t *testing.T) {
	pool := dbPool(t)
	ctx := context.Background()
	tenant, brand := uuid.NewString(), uuid.NewString()
	g := newICCIDs()
	named, unnamed := g.next(), g.next()
	namedID := addSIM(t, pool, tenant, brand, sim{iccid: named, custody: "IN_STOCK", location: "WH-A"})
	addSIM(t, pool, tenant, brand, sim{iccid: unnamed})
	gate := &gateOutbox{OutboxRepository: pgstore.NewOutboxRepository(pool), entered: make(chan struct{}), release: make(chan struct{})}
	u := New(Deps{Repo: pgstore.NewStockCountRepository(pool), Outbox: gate, Tx: pgstore.NewRepeatableReadTxManager(pool)})

	type result struct {
		c   *dom.Count
		err error
	}
	done := make(chan result, 1)
	go func() {
		c, _, err := u.Submit(ctx, tenant, brand, "ops", submission("count-concurrent", "WH-A", named, unnamed))
		done <- result{c, err}
	}()
	select {
	case <-gate.entered:
	case r := <-done:
		t.Fatalf("the count ended before its outbox write: %v", r.err)
	case <-time.After(60 * time.Second):
		t.Fatal("the count never reached its outbox write")
	}
	for _, iccid := range []string{named, ""} {
		rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		start := time.Now()
		got, err := pgstore.NewActivationRepository(pool).ReserveSIM(rctx, activation.SIMReservation{
			TenantID: tenant, BrandID: brand, SIMType: "PHYSICAL", ICCID: iccid, OrderID: uuid.NewString(),
			ProvisioningID: uuid.NewString(), CustomerID: uuid.NewString(), AccountID: uuid.NewString(), Actor: "test"})
		cancel()
		if err != nil || time.Since(start) > 3*time.Second {
			close(gate.release)
			t.Fatalf("reservation of %q during the count: %+v %v after %s", iccid, got, err, time.Since(start))
		}
	}
	close(gate.release)
	r := <-done
	if r.err != nil {
		t.Fatal(r.err)
	}
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM ordering.sim_records WHERE sim_id = $1::uuid`, namedID).Scan(&status); err != nil || status != "ASSIGNED" {
		t.Fatalf("the reservation did not stand: %s %v", status, err)
	}
	// The count read its snapshot before the reservations: both SIMs were in INVENTORY.
	f := allFindings(t, newUC(pool), tenant, brand, r.c.CountID)
	if m := f[dom.CountedCustodyMismatch]; len(m) != 1 || m[0].ICCID != unnamed || m[0].Observed.Status != "INVENTORY" {
		t.Fatalf("snapshot findings %+v", m)
	}
}

// Reconciliation refuses to run outside REPEATABLE READ.
func TestIntegrationStockCountRequiresRepeatableRead(t *testing.T) {
	pool := dbPool(t)
	u := New(Deps{Repo: pgstore.NewStockCountRepository(pool), Outbox: pgstore.NewOutboxRepository(pool),
		Tx: pgstore.NewTxManager(pool)})
	g := newICCIDs()
	if _, _, err := u.Submit(context.Background(), uuid.NewString(), uuid.NewString(), "ops",
		submission("count-iso", "WH-A", g.next())); !errors.Is(err, dom.ErrNotRepeatableRead) {
		t.Fatalf("READ COMMITTED reconciliation: %v; want ErrNotRepeatableRead", err)
	}
}

// A realistic full count: 50,000 lines against a brand holding 50,000 SIMs,
// within the CI timeout.
func TestIntegrationA50000LineStockCountIsReconciled(t *testing.T) {
	pool := dbPool(t)
	ctx := context.Background()
	u := newUC(pool)
	tenant, brand := uuid.NewString(), uuid.NewString()
	prefix := fmt.Sprintf("8901243%06d", rand.Intn(1000000))
	// 49,000 SIMs IN_STOCK at WH-BIG (100 of them UNVERIFIED), 1,000 elsewhere.
	if _, err := pool.Exec(ctx, `INSERT INTO ordering.sim_records (tenant_id, brand_id, iccid, sim_type, status,
		provider_verification, custody_state, custody_location)
		SELECT $1::uuid, $2::uuid, $3 || lpad(g::text, 7, '0'), 'PHYSICAL', 'INVENTORY',
		       CASE WHEN g <= 100 THEN 'UNVERIFIED' ELSE 'VERIFIED' END,
		       CASE WHEN g <= 49000 THEN 'IN_STOCK' ELSE 'UNRECORDED' END,
		       CASE WHEN g <= 49000 THEN 'WH-BIG' ELSE '' END
		  FROM generate_series(1, 50000) g`, tenant, brand, prefix); err != nil {
		t.Fatal(err)
	}
	id := func(g int) string { return fmt.Sprintf("%s%07d", prefix, g) }
	lines := make([]string, 0, dom.MaxLines)
	for g := 501; g <= 49000; g++ { // 48,500 counted; 1..500 missing
		lines = append(lines, id(g))
	}
	for g := 0; g < 1000; g++ { // never registered
		lines = append(lines, fmt.Sprintf("8901249%06d%07d", rand.Intn(1000000), g))
	}
	for g := 501; g <= 800; g++ { // 300 duplicates
		lines = append(lines, spaced(id(g)))
	}
	for len(lines) < dom.MaxLines { // 200 invalid
		lines = append(lines, "X"+id(len(lines)))
	}
	start := time.Now()
	c, _, err := u.Submit(ctx, tenant, brand, "ops", submission("count-50k", "WH-BIG", lines...))
	elapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("50,000-line count reconciled in %s", elapsed)
	if c.Totals != (dom.Totals{LineCount: 50000, ValidLines: 49500, InvalidLines: 200, DuplicateLines: 300, DistinctICCIDs: 49500}) {
		t.Fatalf("totals %+v", c.Totals)
	}
	want := map[string]int{dom.InvalidICCID: 200, dom.DuplicateInCount: 300, dom.CountedNotRegistered: 1000,
		dom.CountedCustodyMismatch: 0, dom.RegisteredNotCounted: 500, dom.InStockNotVerified: 100, dom.LostOrRetiredAssigned: 0}
	for k, n := range want {
		if c.Findings[k] != n {
			t.Errorf("%s: %d, want %d", k, c.Findings[k], n)
		}
	}
	var stored int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM ordering.sim_stock_count_lines WHERE tenant_id = $1::uuid AND count_id = $2::uuid`,
		tenant, c.CountID).Scan(&stored); err != nil || stored != 50000 {
		t.Fatalf("stored lines %d %v", stored, err)
	}
	if elapsed > 5*time.Minute {
		t.Fatalf("50,000-line reconciliation took %s", elapsed)
	}
}
