//go:build integration

package simimport

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	actdom "zoikonex/order-management-provisioning/internal/domain/activation"
	"zoikonex/order-management-provisioning/internal/domain/sim"
	dom "zoikonex/order-management-provisioning/internal/domain/simimport"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	ucactivation "zoikonex/order-management-provisioning/internal/usecase/activation"
)

// These tests run against PostgreSQL at the newest migration (000008 to
// 000012), through the real SIM import, in the OMP PostgreSQL CI job
// (OMP_INTEGRATION_DSN, -tags integration). They skip without the DSN, and that
// job fails on any skip. All ICCIDs are synthetic (prefix 8999); failures print
// only their last four digits.

type dbEnv struct {
	pool       *pgxpool.Pool
	u          *Usecase
	activation *ucactivation.Usecase
	tenants    []string
}

func setupDB(t *testing.T) *dbEnv {
	t.Helper()
	dsn := os.Getenv("OMP_INTEGRATION_DSN")
	if dsn == "" {
		t.Skip("OMP_INTEGRATION_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	e := &dbEnv{pool: pool}
	tx := pgstore.NewTxManager(pool)
	activationRepo := pgstore.NewActivationRepository(pool)
	e.activation = ucactivation.New(ucactivation.Deps{Repo: activationRepo, Tx: tx})
	e.u = New(Deps{Repo: pgstore.NewSIMImportRepository(pool), Publisher: e.activation,
		Ownership: activationRepo, Outbox: pgstore.NewOutboxRepository(pool), Tx: tx})
	t.Cleanup(func() {
		// sim_records rows are kept (soft delete only; synthetic ICCIDs are
		// fresh every run). Batches, rows and events are removed.
		c := context.Background()
		for _, tn := range e.tenants {
			_, _ = pool.Exec(c, `DELETE FROM ordering.outbox WHERE aggregate_id IN
				(SELECT batch_id::text FROM ordering.sim_import_batches WHERE tenant_id = $1::uuid)`, tn)
			_, _ = pool.Exec(c, `DELETE FROM ordering.sim_import_rows WHERE tenant_id = $1::uuid`, tn)
			_, _ = pool.Exec(c, `DELETE FROM ordering.sim_import_batches WHERE tenant_id = $1::uuid`, tn)
		}
		pool.Close()
	})
	return e
}

func (e *dbEnv) tenant() string {
	id := uuid.NewString()
	e.tenants = append(e.tenants, id)
	return id
}

// iccids returns synthetic 20-digit ICCIDs base+from .. base+to-1.
type iccidSpace string

func newSpace() iccidSpace { return iccidSpace(fmt.Sprintf("8999%08d", rand.Intn(100000000))) }

func (s iccidSpace) at(n int) string { return fmt.Sprintf("%s%08d", s, n) }

func (s iccidSpace) rows(from, to int) []dom.SourceRow {
	out := make([]dom.SourceRow, 0, to-from)
	for n := from; n < to; n++ {
		out = append(out, dom.SourceRow{ICCID: s.at(n), SIMType: "ESIM"})
	}
	return out
}

func last4(iccid string) string {
	if len(iccid) < 4 {
		return iccid
	}
	return "…" + iccid[len(iccid)-4:]
}

func (e *dbEnv) stage(t *testing.T, tenant, brand, ref string, rows []dom.SourceRow) *dom.Batch {
	t.Helper()
	b, _, err := e.u.Stage(context.Background(), StageInput{TenantID: tenant, BrandID: brand, BatchReference: ref,
		SourceAccount: "synthetic", SourceFileName: ref + ".csv",
		SourceFileSHA256: fmt.Sprintf("%064x", rand.Int63()), SnapshotAt: time.Now(), Actor: "ops@test", Rows: rows})
	if err != nil {
		t.Fatalf("stage %s: %v", ref, err)
	}
	return b
}

func (e *dbEnv) count(t *testing.T, q string, args ...any) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A batch is staged (nothing enters stock), approved, and its accepted SIMs
// land in ordering.sim_records UNVERIFIED; rejection after a decision is
// refused.
func TestIntegrationBatchIsStagedThenPublishedIntoStock(t *testing.T) {
	e := setupDB(t)
	ctx := context.Background()
	tenant, other, brand := e.tenant(), e.tenant(), uuid.NewString()
	sp := newSpace()
	held := sp.at(1)
	if _, err := e.pool.Exec(ctx, `INSERT INTO ordering.sim_records (tenant_id, brand_id, iccid, sim_type, status)
		VALUES ($1::uuid, $2::uuid, $3, 'ESIM', 'INVENTORY')`, other, uuid.NewString(), held); err != nil {
		t.Fatalf("seed other tenant's SIM: %v", err)
	}
	b := e.stage(t, tenant, brand, "it-batch-"+tenant[:8], []dom.SourceRow{
		{ICCID: sp.at(2), SIMType: "ESIM", EID: "89049032000000000000000000000002"},
		{ICCID: sp.at(3), SIMType: "PHYSICAL"},
		{ICCID: held, SIMType: "ESIM"},
		{ICCID: sp.at(2), SIMType: "ESIM"},
		{ICCID: "not-an-iccid", SIMType: "ESIM"},
	})
	if b.TotalRows != 5 || b.AcceptedRows != 2 || b.QuarantinedRows != 2 || b.DuplicateRows != 1 {
		t.Fatalf("totals %+v", b)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM ordering.sim_records WHERE tenant_id = $1::uuid`, tenant); n != 0 {
		t.Fatal("staging put SIMs into stock")
	}
	quarantined, err := e.u.Rows(ctx, tenant, brand, b.BatchID, "QUARANTINED", 10, 0)
	if err != nil || len(quarantined) != 2 || quarantined[0].Reason != dom.ReasonOtherTenant || quarantined[1].Reason != dom.ReasonInvalidICCID ||
		quarantined[1].ICCID != "not-an-iccid" {
		t.Fatalf("quarantined rows: %d %v", len(quarantined), err)
	}

	got, err := e.u.Approve(ctx, tenant, brand, b.BatchID, b.Version, "counts match the export", "lead@test")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != dom.StatusApproved || *got.PublishedRows != 2 || *got.AlreadyHeldRows != 0 || *got.RefusedOtherTenant != 0 {
		t.Fatalf("decision %+v", got)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM ordering.sim_records WHERE tenant_id = $1::uuid AND brand_id = $2::uuid
		AND status = 'INVENTORY' AND provider_verification = 'UNVERIFIED' AND import_batch_ref = $3`,
		tenant, brand, b.BatchReference); n != 2 {
		t.Fatalf("%d UNVERIFIED SIMs in stock, want 2", n)
	}
	if _, err := e.u.Reject(ctx, tenant, brand, b.BatchID, got.Version, "too late", "lead@test"); !errors.Is(err, dom.ErrNotStaged) {
		t.Fatalf("decide twice: %v", err)
	}

	// Rejection publishes nothing.
	r := e.stage(t, tenant, brand, "it-reject-"+tenant[:8], sp.rows(10, 12))
	if got, err := e.u.Reject(ctx, tenant, brand, r.BatchID, r.Version, "wrong account's file", "lead@test"); err != nil || got.Status != dom.StatusRejected {
		t.Fatalf("reject: %v", err)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM ordering.sim_records WHERE iccid = ANY($1)`, []string{sp.at(10), sp.at(11)}); n != 0 {
		t.Fatal("a rejected batch published SIMs")
	}
}

// Issue #192: one lock per ICCID exhausted PostgreSQL's shared lock table
// ("out of shared memory") well below the 50,000-row limit. 20,000 synthetic
// ICCIDs are staged and published in one batch each.
func TestIntegrationA20000RowBatchIsStagedAndPublished(t *testing.T) {
	e := setupDB(t)
	ctx := context.Background()
	tenant, brand := e.tenant(), uuid.NewString()
	const n = 20000
	sp := newSpace()
	b := e.stage(t, tenant, brand, "it-large-"+tenant[:8], sp.rows(0, n))
	if b.TotalRows != n || b.AcceptedRows != n {
		t.Fatalf("staged %d rows, %d accepted; want %d", b.TotalRows, b.AcceptedRows, n)
	}
	got, err := e.u.Approve(ctx, tenant, brand, b.BatchID, b.Version, "large export", "lead@test")
	if err != nil {
		t.Fatalf("approve a %d-row batch: %v", n, err)
	}
	if *got.PublishedRows != n || *got.AlreadyHeldRows != 0 || *got.RefusedOtherTenant != 0 {
		t.Fatalf("published %d, held %d, refused %d", *got.PublishedRows, *got.AlreadyHeldRows, *got.RefusedOtherTenant)
	}
	if c := e.count(t, `SELECT COUNT(DISTINCT iccid) FROM ordering.sim_records WHERE tenant_id = $1::uuid AND brand_id = $2::uuid
		AND provider_verification = 'UNVERIFIED'`, tenant, brand); c != n {
		t.Fatalf("%d SIMs in stock, want %d", c, n)
	}
	// Re-staging the whole export under a new reference adds nothing.
	again := e.stage(t, tenant, brand, "it-large-again-"+tenant[:8], sp.rows(0, n))
	got, err = e.u.Approve(ctx, tenant, brand, again.BatchID, again.Version, "re-run", "lead@test")
	if err != nil || *got.PublishedRows != 0 || *got.AlreadyHeldRows != n {
		t.Fatalf("re-run: %v", err)
	}
}

// Three batches whose ICCIDs overlap (two tenants, and two brands of one
// tenant) are staged at the same moment and then approved at the same moment:
// every ICCID ends with exactly one holder, nothing deadlocks, and every
// batch's counts add up.
func TestIntegrationConcurrentOverlappingBatchesHaveOneHolderPerICCID(t *testing.T) {
	e := setupDB(t)
	ctx := context.Background()
	tenantA, tenantB := e.tenant(), e.tenant()
	brandA1, brandA2, brandB := uuid.NewString(), uuid.NewString(), uuid.NewString()
	sp := newSpace()
	type owner struct{ tenant, brand, ref string }
	owners := []owner{
		{tenantA, brandA1, "it-race-a1-" + tenantA[:8]},
		{tenantB, brandB, "it-race-b-" + tenantB[:8]},
		{tenantA, brandA2, "it-race-a2-" + tenantA[:8]},
	}
	windows := [][2]int{{0, 3000}, {2000, 5000}, {1000, 4000}} // every ICCID in 1000..4000 is in two or three batches
	batches := make([]*dom.Batch, len(owners))
	var wg sync.WaitGroup
	errs := make(chan error, 2*len(owners))
	for i := range owners {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			b, _, err := e.u.Stage(ctx, StageInput{TenantID: owners[i].tenant, BrandID: owners[i].brand,
				BatchReference: owners[i].ref, SourceAccount: "synthetic", SourceFileName: "race.csv",
				SourceFileSHA256: fmt.Sprintf("%064x", i+1), SnapshotAt: time.Now(), Actor: "ops@test",
				Rows: sp.rows(windows[i][0], windows[i][1])})
			if err != nil {
				errs <- fmt.Errorf("stage %d: %w", i, err)
				return
			}
			batches[i] = b
		}(i)
	}
	wg.Wait()
	select {
	case err := <-errs:
		t.Fatal(err)
	default:
	}
	for i, b := range batches {
		if b.AcceptedRows != windows[i][1]-windows[i][0] {
			t.Fatalf("batch %d: %d accepted, want all (nothing was held when staged)", i, b.AcceptedRows)
		}
	}
	decided := make([]*dom.Batch, len(owners))
	start := make(chan struct{})
	for i := range owners {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			got, err := e.u.Approve(ctx, owners[i].tenant, owners[i].brand, batches[i].BatchID, batches[i].Version, "race", "lead@test")
			if err != nil {
				errs <- fmt.Errorf("approve %d: %w", i, err)
				return
			}
			decided[i] = got
		}(i)
	}
	close(start)
	wg.Wait()
	select {
	case err := <-errs:
		t.Fatal(err)
	default:
	}
	union := 5000
	published := 0
	for i, got := range decided {
		if *got.AlreadyHeldRows != 0 || *got.PublishedRows+*got.RefusedOtherTenant != got.AcceptedRows {
			t.Fatalf("batch %d: published %d + refused %d != accepted %d (held %d)", i,
				*got.PublishedRows, *got.RefusedOtherTenant, got.AcceptedRows, *got.AlreadyHeldRows)
		}
		published += *got.PublishedRows
	}
	if published != union {
		t.Fatalf("%d SIMs published in all, want %d (one per ICCID)", published, union)
	}
	all := make([]string, 0, union)
	for n := 0; n < union; n++ {
		all = append(all, sp.at(n))
	}
	if c := e.count(t, `SELECT COUNT(*) FROM ordering.sim_records WHERE iccid = ANY($1)`, all); c != union {
		t.Fatalf("%d SIM records for %d ICCIDs", c, union)
	}
	// Each holder is a batch that contained the ICCID.
	rows, err := e.pool.Query(ctx, `SELECT iccid, tenant_id::text, brand_id::text FROM ordering.sim_records WHERE iccid = ANY($1)`, all)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var iccid, tn, br string
		if err := rows.Scan(&iccid, &tn, &br); err != nil {
			t.Fatal(err)
		}
		var n int
		fmt.Sscanf(iccid[len(sp):], "%d", &n)
		ok := false
		for i, o := range owners {
			if o.tenant == tn && o.brand == br && n >= windows[i][0] && n < windows[i][1] {
				ok = true
			}
		}
		if !ok {
			t.Fatalf("ICCID %s is held by a batch that did not contain it", last4(iccid))
		}
	}
}

// Conflicts across tenants and across brands of one tenant, on every write
// path: batch staging, batch publication, the direct SIM import and the legacy
// POST /v1/sims insert. Nothing is reassigned.
func TestIntegrationCrossTenantAndCrossBrandICCIDConflicts(t *testing.T) {
	e := setupDB(t)
	ctx := context.Background()
	tenant, otherTenant := e.tenant(), e.tenant()
	brandA, brandB, brandU := uuid.NewString(), uuid.NewString(), uuid.NewString()
	sp := newSpace()
	x, y := sp.at(1), sp.at(2)

	a := e.stage(t, tenant, brandA, "it-owner-"+tenant[:8], []dom.SourceRow{{ICCID: x, SIMType: "ESIM"}})
	if _, err := e.u.Approve(ctx, tenant, brandA, a.BatchID, a.Version, "ok", "lead@test"); err != nil {
		t.Fatal(err)
	}

	// Staging: another brand of the tenant, and another tenant, see x quarantined.
	b := e.stage(t, tenant, brandB, "it-sibling-"+tenant[:8], []dom.SourceRow{{ICCID: x, SIMType: "ESIM"}, {ICCID: y, SIMType: "ESIM"}})
	q, _ := e.u.Rows(ctx, tenant, brandB, b.BatchID, dom.OutcomeQuarantined, 10, 0)
	if b.AcceptedRows != 1 || len(q) != 1 || q[0].Reason != dom.ReasonOtherBrand {
		t.Fatalf("sibling brand staging: %d accepted, %d quarantined", b.AcceptedRows, len(q))
	}
	u := e.stage(t, otherTenant, brandU, "it-other-"+otherTenant[:8], []dom.SourceRow{{ICCID: x, SIMType: "ESIM"}})
	q, _ = e.u.Rows(ctx, otherTenant, brandU, u.BatchID, dom.OutcomeQuarantined, 10, 0)
	if len(q) != 1 || q[0].Reason != dom.ReasonOtherTenant {
		t.Fatalf("other tenant staging: %d quarantined", len(q))
	}

	// Direct import: refused for the sibling brand and the other tenant.
	for _, who := range []struct{ tenant, brand string }{{tenant, brandB}, {otherTenant, brandU}} {
		res, err := e.activation.ImportSIMs(ctx, who.tenant, who.brand, "it-direct", "US", []actdom.InventorySIM{{ICCID: x, SIMType: "ESIM"}})
		if err != nil || res.Added != 0 || len(res.AlreadyHeld) != 0 || len(res.OtherTenant) != 1 {
			t.Fatalf("direct import by another owner: %v", err)
		}
	}

	// Legacy POST /v1/sims: refused, also for the spaced form of the ICCID.
	spaced := x[:4] + " " + x[4:8] + "-" + x[8:]
	err := pgstore.NewSIMRepository(e.pool).Create(ctx, &sim.SIMRecord{TenantID: otherTenant, BrandID: brandU,
		ICCID: spaced, SIMType: "ESIM", Status: sim.StatusInventory, JurisdictionCode: "US"})
	if !errors.Is(err, sim.ErrICCIDAlreadyRegistered) {
		t.Fatalf("legacy insert of a held ICCID: %v", err)
	}

	// y was free when brand B staged it; the other tenant takes it first, so
	// brand B's publication refuses it.
	if res, err := e.activation.ImportSIMs(ctx, otherTenant, brandU, "it-direct-y", "US", []actdom.InventorySIM{{ICCID: y, SIMType: "ESIM"}}); err != nil || res.Added != 1 {
		t.Fatalf("other tenant takes y: %v", err)
	}
	got, err := e.u.Approve(ctx, tenant, brandB, b.BatchID, b.Version, "ok", "lead@test")
	if err != nil || *got.PublishedRows != 0 || *got.RefusedOtherTenant != 1 {
		t.Fatalf("sibling publication: %v", err)
	}

	for iccid, want := range map[string][2]string{x: {tenant, brandA}, y: {otherTenant, brandU}} {
		var tn, br string
		var n int
		if err := e.pool.QueryRow(ctx, `SELECT COUNT(*) OVER (), tenant_id::text, brand_id::text FROM ordering.sim_records
			WHERE upper(regexp_replace(iccid, '[[:space:]-]', '', 'g')) = $1`, iccid).Scan(&n, &tn, &br); err != nil {
			t.Fatal(err)
		}
		if n != 1 || tn != want[0] || br != want[1] {
			t.Fatalf("ICCID %s: %d records, holder changed", last4(iccid), n)
		}
	}
}

// A brand never reads, lists the rows of, approves or rejects another brand's
// batch, even of the same tenant: it is not found, the batch is untouched, and
// the other brand may use the same reference for its own batch.
func TestIntegrationAnotherBrandCannotReadOrDecideABatch(t *testing.T) {
	e := setupDB(t)
	ctx := context.Background()
	tenant, brandA, brandB := e.tenant(), uuid.NewString(), uuid.NewString()
	sp := newSpace()
	ref := "it-brand-" + tenant[:8]
	a := e.stage(t, tenant, brandA, ref, sp.rows(0, 3))

	if _, err := e.u.Get(ctx, tenant, brandB, a.BatchID); !errors.Is(err, dom.ErrNotFound) {
		t.Fatalf("get: %v", err)
	}
	if rows, err := e.u.Rows(ctx, tenant, brandB, a.BatchID, "", 10, 0); !errors.Is(err, dom.ErrNotFound) || len(rows) != 0 {
		t.Fatalf("rows: %d %v", len(rows), err)
	}
	if rows, err := pgstore.NewSIMImportRepository(e.pool).Rows(ctx, tenant, brandB, a.BatchID, "", 10, 0); err != nil || len(rows) != 0 {
		t.Fatalf("repository rows for another brand: %d %v", len(rows), err)
	}
	if _, err := e.u.Approve(ctx, tenant, brandB, a.BatchID, a.Version, "ok", "x@test"); !errors.Is(err, dom.ErrNotFound) {
		t.Fatalf("approve: %v", err)
	}
	if _, err := e.u.Reject(ctx, tenant, brandB, a.BatchID, a.Version, "no", "x@test"); !errors.Is(err, dom.ErrNotFound) {
		t.Fatalf("reject: %v", err)
	}
	if list, err := e.u.List(ctx, tenant, brandB, 50); err != nil || len(list) != 0 {
		t.Fatalf("list: %d %v", len(list), err)
	}
	still, err := e.u.Get(ctx, tenant, brandA, a.BatchID)
	if err != nil || still.Status != dom.StatusStaged || still.Version != a.Version {
		t.Fatalf("the batch was changed: %v", err)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM ordering.sim_records WHERE iccid = ANY($1)`, []string{sp.at(0), sp.at(1), sp.at(2)}); n != 0 {
		t.Fatal("another brand's decision published SIMs")
	}
	// Brand B's own batch under the same reference is a new batch, not a
	// conflict that would reveal brand A's.
	b, replay, err := e.u.Stage(ctx, StageInput{TenantID: tenant, BrandID: brandB, BatchReference: ref, SourceAccount: "synthetic",
		SourceFileName: "b.csv", SourceFileSHA256: fmt.Sprintf("%064x", 7), SnapshotAt: time.Now(), Actor: "ops@test", Rows: sp.rows(10, 11)})
	if err != nil || replay || b.BatchID == a.BatchID {
		t.Fatalf("same reference, other brand: %v %v", replay, err)
	}
}

// Concurrent approvals of one batch version: exactly one publishes; the rest
// are refused and publish nothing.
func TestIntegrationConcurrentApprovalsPublishOnce(t *testing.T) {
	e := setupDB(t)
	ctx := context.Background()
	tenant, brand := e.tenant(), uuid.NewString()
	sp := newSpace()
	b := e.stage(t, tenant, brand, "it-approve-race-"+tenant[:8], sp.rows(0, 500))
	const approvers = 8
	var wg sync.WaitGroup
	results := make(chan error, approvers)
	start := make(chan struct{})
	for i := 0; i < approvers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := e.u.Approve(ctx, tenant, brand, b.BatchID, b.Version, "race", "lead@test")
			results <- err
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	ok := 0
	for err := range results {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, dom.ErrVersionConflict), errors.Is(err, dom.ErrNotStaged):
		default:
			t.Fatalf("unexpected approval error: %v", err)
		}
	}
	if ok != 1 {
		t.Fatalf("%d approvals succeeded, want exactly 1", ok)
	}
	got, err := e.u.Get(ctx, tenant, brand, b.BatchID)
	if err != nil || got.Status != dom.StatusApproved || *got.PublishedRows != 500 {
		t.Fatalf("batch after the race: %v", err)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM ordering.sim_records WHERE tenant_id = $1::uuid`, tenant); n != 500 {
		t.Fatalf("%d SIMs in stock, want 500", n)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM ordering.outbox WHERE aggregate_id = $1 AND event_type = $2`, b.BatchID, EventApproved); n != 1 {
		t.Fatalf("%d approval events, want 1", n)
	}
}

// Re-importing a SIM the brand already holds leaves its reservation, custody
// state, verification and custody history exactly as they are.
func TestIntegrationRepublishingKeepsReservationAndCustody(t *testing.T) {
	e := setupDB(t)
	ctx := context.Background()
	tenant, brand := e.tenant(), uuid.NewString()
	sp := newSpace()
	iccid := sp.at(1)
	order := uuid.NewString()
	var simID string
	if err := e.pool.QueryRow(ctx, `INSERT INTO ordering.sim_records (tenant_id, brand_id, iccid, sim_type, status,
		provider_verification, order_id, reserved_at, custody_state, custody_changed_by)
		VALUES ($1::uuid, $2::uuid, $3, 'PHYSICAL', 'ASSIGNED', 'VERIFIED', $4::uuid, NOW(), 'DISPATCHED', 'ops@test')
		RETURNING sim_id::text`, tenant, brand, iccid, order).Scan(&simID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO ordering.sim_custody_events (tenant_id, brand_id, sim_id, iccid, from_state, to_state,
		reason, created_by) VALUES ($1::uuid, $2::uuid, $3::uuid, $4, 'IN_STOCK', 'DISPATCHED', 'shipped', 'ops@test')`,
		tenant, brand, simID, iccid); err != nil {
		t.Fatal(err)
	}
	snapshot := func() string {
		var s string
		if err := e.pool.QueryRow(ctx, `SELECT concat_ws('|', status, provider_verification, order_id, reserved_at, custody_state,
			custody_changed_by, version, (SELECT COUNT(*) FROM ordering.sim_custody_events WHERE sim_id = $1::uuid))
			FROM ordering.sim_records WHERE sim_id = $1::uuid`, simID).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	before := snapshot()
	b := e.stage(t, tenant, brand, "it-keep-"+tenant[:8], []dom.SourceRow{{ICCID: iccid, SIMType: "PHYSICAL"}, {ICCID: sp.at(2), SIMType: "PHYSICAL"}})
	got, err := e.u.Approve(ctx, tenant, brand, b.BatchID, b.Version, "ok", "lead@test")
	if err != nil || *got.PublishedRows != 1 || *got.AlreadyHeldRows != 1 {
		t.Fatalf("republish: %v", err)
	}
	if after := snapshot(); after != before {
		t.Fatal("re-import changed the held SIM's reservation, custody or history")
	}
}
