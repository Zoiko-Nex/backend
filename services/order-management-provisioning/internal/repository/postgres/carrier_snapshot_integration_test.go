//go:build integration

package postgres_test

// Issue #230: migration 000016 (carrier snapshot on order activations).
//
//	OMP_INTEGRATION_DSN='postgres://…/omp?sslmode=disable' \
//	  go test -tags integration ./internal/repository/postgres/ -run 'CarrierSnapshot|Migration000016' -v
//
// The legacy* statements below are the exact SQL of the Order Management
// build before issue #230 (internal/repository/postgres/activation.go), so
// these tests show what an old instance does against the new schema: its
// inserts are refused with an explicit error, its reads, updates and worker
// claims keep working and never touch the snapshot. Every value is synthetic.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ─── the pre-#230 build's SQL, verbatim ──────────────────────────────────────

const legacyInsertSQL = `
		INSERT INTO ordering.order_activations (
			activation_id, tenant_id, brand_id, external_order_reference, request_fingerprint,
			order_id, provisioning_id, sim_id, customer_id, account_id, product_id, sim_type,
			plan_reference, billing_reference, postal_code, emergency_address,
			payment_provider, payment_authorization_ref, payment_amount_minor, payment_currency,
			status, next_check_at, deadline_at,
			country_code, jurisdiction_code, data_residency_region,
			correlation_id, trace_id, created_by, updated_by, source_system
		) VALUES (
			$1::uuid, $2::uuid, $3::uuid, $4, $5,
			$6::uuid, $7::uuid, NULLIF($8,'')::uuid, $9::uuid, $10::uuid, $11::uuid, $12,
			$13, $14, $15, $16::jsonb,
			$17, $18, $19, $20,
			$21, $22, $23,
			$24, $25, $26,
			$27, $28, $29, $29, 'RETAIL_ORDER_ACTIVATION'
		) RETURNING version, created_at, updated_at`

const legacyUpdateSQL = `
		UPDATE ordering.order_activations SET
			status = $3, provider_status = $4, provider_transaction_id = $5, provider_result_code = $6,
			confirmed_by = $7, msisdn = $8, failure_code = $9, failure_reason = $10,
			checks = $11, next_check_at = $12, submitted_at = $13, confirmed_at = $14,
			sim_id = NULLIF($15,'')::uuid,
			updated_by = $16, updated_at = NOW(), version = version + 1
		WHERE tenant_id = $1::uuid AND activation_id = $2::uuid AND version = $17
		RETURNING version, updated_at`

const legacyClaimSQL = `
		WITH due AS (
			SELECT activation_id
			  FROM ordering.order_activations
			 WHERE status IN ('SIM_RESERVED','SUBMITTED','REQUIRES_ATTENTION')
			   AND next_check_at <= $1
			 ORDER BY next_check_at
			 LIMIT $3
			   FOR UPDATE SKIP LOCKED
		)
		UPDATE ordering.order_activations a
		   SET next_check_at = $1 + make_interval(secs => $2)
		  FROM due
		 WHERE a.activation_id = due.activation_id
		RETURNING a.tenant_id::text, a.activation_id::text`

const legacySelectSQL = `SELECT
	a.activation_id::text, a.tenant_id::text, a.brand_id::text, a.external_order_reference, a.request_fingerprint,
	a.order_id::text, a.provisioning_id::text, COALESCE(a.sim_id::text, ''), COALESCE(s.iccid, ''),
	a.customer_id::text, a.account_id::text, a.product_id::text, a.sim_type,
	a.plan_reference, a.billing_reference, a.postal_code, a.emergency_address,
	a.payment_provider, a.payment_authorization_ref, a.payment_amount_minor, a.payment_currency,
	a.status, a.provider_status, a.provider_transaction_id, a.provider_result_code, a.confirmed_by,
	a.msisdn, a.failure_code, a.failure_reason, a.checks, a.next_check_at, a.deadline_at,
	a.submitted_at, a.confirmed_at,
	a.country_code, a.jurisdiction_code, a.data_residency_region, a.version, a.correlation_id, a.trace_id,
	COALESCE(a.created_by, ''), COALESCE(a.updated_by, ''), a.created_at, a.updated_at
	FROM ordering.order_activations a
	LEFT JOIN ordering.sim_records s ON s.tenant_id = a.tenant_id AND s.sim_id = a.sim_id
		 WHERE a.tenant_id = $1::uuid AND a.activation_id = $2::uuid`

type queryer interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

type legacyRow struct{ id, tenant, brand string }

func newLegacyRow() legacyRow { return legacyRow{id: uuid(), tenant: uuid(), brand: uuid()} }

func (r legacyRow) baseArgs() []any {
	now := time.Now()
	return []any{
		r.id, r.tenant, r.brand, "ext-" + r.id, strings.Repeat("a", 64),
		uuid(), uuid(), "", uuid(), uuid(), uuid(), "ESIM",
		"syn-plan-ref", "syn-billing-ref", "98101", nil,
		"synthetic-psp", "auth-" + r.id, int64(3900), "USD",
		"SIM_RESERVED", now, now.Add(time.Hour),
		"US", "US-WA", "us-east-1",
		"cor-it", "trace-it", "it-test",
	}
}

// legacyInsert is the old build's Create.
func legacyInsert(ctx context.Context, q queryer, r legacyRow) error {
	var v int
	var c, u time.Time
	return q.QueryRow(ctx, legacyInsertSQL, r.baseArgs()...).Scan(&v, &c, &u)
}

type snapshot struct {
	verification, plan, billing, fingerprint string
	mappingAt, codesAt                       *time.Time
}

func goodSnapshot() snapshot {
	t := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	return snapshot{"VERIFIED", "SYN-IT-PLAN", "SYN-IT-BILLING", "sha256:" + strings.Repeat("0f", 32), &t, &t}
}

// insertWithSnapshot is the old column list plus the issue #230 snapshot, as
// the new build writes it.
func insertWithSnapshot(ctx context.Context, q queryer, r legacyRow, s snapshot) error {
	sql := strings.Replace(legacyInsertSQL, "created_by, updated_by, source_system\n",
		"created_by, updated_by, source_system,\n\t\t\tcarrier_verification, expected_provider_plan, expected_provider_billing_code,\n\t\t\tcatalogue_mapping_fingerprint, catalogue_mapping_verified_at, carrier_codes_verified_at\n", 1)
	sql = strings.Replace(sql, "'RETAIL_ORDER_ACTIVATION'\n", "'RETAIL_ORDER_ACTIVATION',\n\t\t\tNULLIF($30,''), $31, $32, $33, $34, $35\n", 1)
	if !strings.Contains(sql, "$35") || !strings.Contains(sql, "carrier_codes_verified_at") {
		panic("insertWithSnapshot: statement not rewritten")
	}
	args := append(r.baseArgs(), s.verification, s.plan, s.billing, s.fingerprint, s.mappingAt, s.codesAt)
	var v int
	var c, u time.Time
	return q.QueryRow(ctx, sql, args...).Scan(&v, &c, &u)
}

func legacyUpdate(ctx context.Context, q queryer, r legacyRow, status string, version int) (int, error) {
	var v int
	var at time.Time
	now := time.Now()
	failure := ""
	if status == "FAILED" {
		failure = "PROVIDER_REJECTED"
	}
	err := q.QueryRow(ctx, legacyUpdateSQL, r.tenant, r.id,
		status, "PENDING", "ZNIT0001", "", "", "", failure, "",
		1, now.Add(-time.Minute), now, nil, "", "it-test", version).Scan(&v, &at)
	return v, err
}

func legacySelect(ctx context.Context, q queryer, r legacyRow) error {
	rows, err := q.(interface {
		Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	}).Query(ctx, legacySelectSQL, r.tenant, r.id)
	if err != nil {
		return err
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		if len(rows.RawValues()) != 44 {
			return fmt.Errorf("old read returned %d columns", len(rows.RawValues()))
		}
		n++
	}
	if n != 1 {
		return fmt.Errorf("old read returned %d rows", n)
	}
	return rows.Err()
}

func readSnapshot(t *testing.T, ctx context.Context, q queryer, id string) snapshot {
	t.Helper()
	var s snapshot
	if err := q.QueryRow(ctx, `
		SELECT carrier_verification, expected_provider_plan, expected_provider_billing_code,
		       catalogue_mapping_fingerprint, catalogue_mapping_verified_at, carrier_codes_verified_at
		  FROM ordering.order_activations WHERE activation_id = $1::uuid`, id).
		Scan(&s.verification, &s.plan, &s.billing, &s.fingerprint, &s.mappingAt, &s.codesAt); err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	return s
}

func sameSnapshot(a, b snapshot) bool {
	eq := func(x, y *time.Time) bool { return (x == nil) == (y == nil) && (x == nil || x.Equal(*y)) }
	return a.verification == b.verification && a.plan == b.plan && a.billing == b.billing &&
		a.fingerprint == b.fingerprint && eq(a.mappingAt, b.mappingAt) && eq(a.codesAt, b.codesAt)
}

func sqlState(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

// ─── the schema at 000016 ────────────────────────────────────────────────────

func checkLegacyInsertRefused(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	// The old build's whole transaction rolls back: here a routing enrolment
	// written first in the same transaction stands for its order, provisioning
	// record and SIM reservation.
	tenant, brand := uuid(), uuid()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO ordering.fulfilment_routing_enrolments (tenant_id, brand_id) VALUES ($1, $2)`, tenant, brand); err != nil {
		t.Fatal(err)
	}
	err = legacyInsert(ctx, tx, newLegacyRow())
	_ = tx.Rollback(ctx)
	if err == nil || sqlState(err) != "23514" || !strings.Contains(err.Error(), "predates migration 000016") {
		t.Fatalf("old insert = %v (SQLSTATE %s), want the explicit 000016 refusal", err, sqlState(err))
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM ordering.fulfilment_routing_enrolments WHERE tenant_id = $1`, tenant).Scan(&n); err != nil || n != 0 {
		t.Fatalf("the refused transaction left %d rows (%v)", n, err)
	}
}

func TestIntegrationCarrierSnapshotSchemaRules(t *testing.T) {
	checkSnapshotRules(t, context.Background(), blockedRefPool(t))
}

// checkSnapshotRules runs against the shared test database and, in
// TestIntegrationMigration000016UpDownUp, against a database migrated from the
// files on disk.
func checkSnapshotRules(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	checkLegacyInsertRefused(t, ctx, pool)

	// GRANDFATHERED is reserved for rows that existed when 000016 ran.
	none := snapshot{verification: "GRANDFATHERED"}
	if err := insertWithSnapshot(ctx, pool, newLegacyRow(), none); err == nil || sqlState(err) != "23514" {
		t.Fatalf("new GRANDFATHERED row = %v", err)
	}

	bad := map[string]func(s *snapshot){
		"unknown verification":     func(s *snapshot) { s.verification = "TRUSTED" },
		"empty plan":               func(s *snapshot) { s.plan = "" },
		"blank billing":            func(s *snapshot) { s.billing = "  " },
		"DXT0001 plan":             func(s *snapshot) { s.plan = "DXT0001" },
		"dxt0002 billing, spaced":  func(s *snapshot) { s.billing = " Dxt0002 " },
		"fingerprint without hash": func(s *snapshot) { s.fingerprint = "" },
		"upper-case fingerprint":   func(s *snapshot) { s.fingerprint = "sha256:" + strings.Repeat("0F", 32) },
		"short fingerprint":        func(s *snapshot) { s.fingerprint = "sha256:" + strings.Repeat("0f", 31) },
		"no mapping time":          func(s *snapshot) { s.mappingAt = nil },
		"no verification time":     func(s *snapshot) { s.codesAt = nil },
	}
	for name, edit := range bad {
		s := goodSnapshot()
		edit(&s)
		if err := insertWithSnapshot(ctx, pool, newLegacyRow(), s); err == nil || sqlState(err) != "23514" {
			t.Errorf("%s: insert = %v, want a check violation", name, err)
		}
	}

	// DXT0003 is an ordinary code: only DXT0001 and DXT0002 are refused.
	dxt3 := goodSnapshot()
	dxt3.plan = "DXT0003"
	if err := insertWithSnapshot(ctx, pool, newLegacyRow(), dxt3); err != nil {
		t.Fatalf("DXT0003 refused: %v", err)
	}

	r := newLegacyRow()
	want := goodSnapshot()
	if err := insertWithSnapshot(ctx, pool, r, want); err != nil {
		t.Fatalf("complete VERIFIED snapshot refused: %v", err)
	}

	// The snapshot is immutable, column by column.
	for col, val := range map[string]string{
		"carrier_verification":           "'GRANDFATHERED'",
		"expected_provider_plan":         "'SYN-OTHER'",
		"expected_provider_billing_code": "'SYN-OTHER'",
		"catalogue_mapping_fingerprint":  "'sha256:" + strings.Repeat("1e", 32) + "'",
		"catalogue_mapping_verified_at":  "NOW()",
		"carrier_codes_verified_at":      "NOW()",
	} {
		_, err := pool.Exec(ctx, `UPDATE ordering.order_activations SET `+col+` = `+val+` WHERE activation_id = $1::uuid`, r.id)
		if err == nil || !strings.Contains(err.Error(), "immutable") {
			t.Errorf("%s rewritten: %v", col, err)
		}
	}

	// The old build's update, claim and read work on a VERIFIED row and
	// leave its snapshot as it was.
	v, err := legacyUpdate(ctx, pool, r, "SUBMITTED", 1)
	if err != nil || v != 2 {
		t.Fatalf("old update = %d, %v", v, err)
	}
	claimed := false
	rows, err := pool.Query(ctx, legacyClaimSQL, time.Now(), 60.0, 100000)
	if err != nil {
		t.Fatalf("old claim: %v", err)
	}
	for rows.Next() {
		var tenant, id string
		if err := rows.Scan(&tenant, &id); err != nil {
			t.Fatal(err)
		}
		claimed = claimed || id == r.id
	}
	rows.Close()
	if !claimed {
		t.Fatal("old claim did not take the due VERIFIED activation")
	}
	// A finished VERIFIED activation keeps its snapshot too.
	if _, err := legacyUpdate(ctx, pool, r, "FAILED", 2); err != nil {
		t.Fatalf("old update to FAILED: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE ordering.order_activations SET expected_provider_plan = 'SYN-OTHER' WHERE activation_id = $1::uuid`, r.id); err == nil {
		t.Fatal("a finished activation's snapshot was rewritten")
	}
	if err := legacySelect(ctx, pool, r); err != nil {
		t.Fatalf("old read: %v", err)
	}
	if got := readSnapshot(t, ctx, pool, r.id); !sameSnapshot(got, want) {
		t.Fatalf("snapshot changed by the old build: %+v", got)
	}
}

func TestIntegrationCarrierSnapshotIsStoredBySubmit(t *testing.T) {
	e := setupActivation(t)
	ctx := context.Background()
	b := e.newBrand(t, "ZoikoMobileUSA")
	e.stock(t, b, 1, "ESIM")
	a, _, err := e.uc.Submit(ctx, e.request(b, "it-snapshot-1"))
	if err != nil {
		t.Fatal(err)
	}
	got := readSnapshot(t, ctx, e.pool, a.ActivationID)
	if got.verification != "VERIFIED" || got.plan != itPlanCode || got.billing != itBillingCode || got.fingerprint != itFingerprint ||
		got.mappingAt == nil || !got.mappingAt.Equal(time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)) || got.codesAt == nil {
		t.Fatalf("stored snapshot = %+v", got)
	}
	read, err := e.repo.Get(ctx, b.tenant, a.ActivationID)
	if err != nil || read.CarrierVerification != "VERIFIED" || read.ExpectedProviderPlan != itPlanCode ||
		read.CatalogueMappingFingerprint != itFingerprint || read.CarrierCodesVerifiedAt == nil {
		t.Fatalf("repository read = %+v, %v", read, err)
	}

	// The gateway's mappings disagree: refused before anything is written.
	e.gw.mismatch = true
	before := e.count(t, `SELECT count(*) FROM ordering.order_activations WHERE tenant_id = $1`, b.tenant)
	orders := e.count(t, `SELECT count(*) FROM ordering.orders WHERE tenant_id = $1`, b.tenant)
	if _, _, err := e.uc.Submit(ctx, e.request(b, "it-snapshot-2")); err == nil {
		t.Fatal("a mapping mismatch was accepted")
	}
	if e.count(t, `SELECT count(*) FROM ordering.order_activations WHERE tenant_id = $1`, b.tenant) != before ||
		e.count(t, `SELECT count(*) FROM ordering.orders WHERE tenant_id = $1`, b.tenant) != orders {
		t.Fatal("a refused submission wrote rows")
	}
}

// ─── migration 000016 up, down and up again on a fresh database ──────────────

func freshDatabase(t *testing.T) (*pgxpool.Pool, *pgx.Conn) {
	t.Helper()
	dsn := os.Getenv("OMP_INTEGRATION_DSN")
	if dsn == "" {
		t.Skip("OMP_INTEGRATION_DSN not set")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close(context.Background()) })
	name := "omp_m16_" + strings.ReplaceAll(uuid(), "-", "")[:16]
	if _, err := admin.Exec(ctx, `CREATE DATABASE `+name); err != nil {
		t.Fatalf("create scratch database (needs CREATEDB): %v", err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(context.Background(), `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`) })
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Database = name
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	conn, err := pgx.ConnectConfig(ctx, cfg.ConnConfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return pool, conn
}

// runMigration executes one migration file as golang-migrate does: the whole
// file in one simple-protocol call.
func runMigration(ctx context.Context, conn *pgx.Conn, file string) error {
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "migrations", file))
	if err != nil {
		return err
	}
	_, err = conn.PgConn().Exec(ctx, string(b)).ReadAll()
	return err
}

func migrateUpTo(t *testing.T, ctx context.Context, conn *pgx.Conn, last string) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "..", "..", "migrations", "*.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(files)
	for _, f := range files {
		base := filepath.Base(f)
		if base[:6] > last {
			break
		}
		if err := runMigration(ctx, conn, base); err != nil {
			t.Fatalf("%s: %v", base, err)
		}
	}
}

func columnExists(t *testing.T, ctx context.Context, pool *pgxpool.Pool, col string) bool {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
		WHERE table_schema = 'ordering' AND table_name = 'order_activations' AND column_name = $1`, col).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n == 1
}

const (
	up16   = "000016_order_activation_carrier_snapshot.up.sql"
	down16 = "000016_order_activation_carrier_snapshot.down.sql"
)

func TestIntegrationMigration000016UpDownUp(t *testing.T) {
	pool, conn := freshDatabase(t)
	ctx := context.Background()
	migrateUpTo(t, ctx, conn, "000015")

	// Rows of the old build, one in flight and one finished.
	inFlight, finished := newLegacyRow(), newLegacyRow()
	for _, r := range []legacyRow{inFlight, finished} {
		if err := legacyInsert(ctx, pool, r); err != nil {
			t.Fatalf("old insert before 000016: %v", err)
		}
	}
	if _, err := legacyUpdate(ctx, pool, finished, "FAILED", 1); err != nil {
		t.Fatal(err)
	}

	if err := runMigration(ctx, conn, up16); err != nil {
		t.Fatalf("000016 up: %v", err)
	}
	// Existing rows, whatever their status, are GRANDFATHERED with no snapshot.
	for _, r := range []legacyRow{inFlight, finished} {
		if got := readSnapshot(t, ctx, pool, r.id); !sameSnapshot(got, snapshot{verification: "GRANDFATHERED"}) {
			t.Fatalf("backfilled row = %+v", got)
		}
	}
	checkLegacyInsertRefused(t, ctx, pool)
	// A grandfathered row keeps working under the old build's update.
	if _, err := legacyUpdate(ctx, pool, inFlight, "SUBMITTED", 1); err != nil {
		t.Fatalf("old update of a grandfathered row: %v", err)
	}

	// Only GRANDFATHERED rows: the rollback succeeds and keeps the rows.
	if err := runMigration(ctx, conn, down16); err != nil {
		t.Fatalf("000016 down with only GRANDFATHERED rows: %v", err)
	}
	if columnExists(t, ctx, pool, "carrier_verification") || columnExists(t, ctx, pool, "catalogue_mapping_fingerprint") {
		t.Fatal("the rollback left the snapshot columns")
	}
	for _, r := range []legacyRow{inFlight, finished} {
		if err := legacySelect(ctx, pool, r); err != nil {
			t.Fatalf("row lost by the rollback: %v", err)
		}
	}
	// At 000015 again the old build inserts as before.
	again := newLegacyRow()
	if err := legacyInsert(ctx, pool, again); err != nil {
		t.Fatalf("old insert after the rollback: %v", err)
	}

	if err := runMigration(ctx, conn, up16); err != nil {
		t.Fatalf("000016 re-applied: %v", err)
	}
	for _, r := range []legacyRow{inFlight, finished, again} {
		if got := readSnapshot(t, ctx, pool, r.id); got.verification != "GRANDFATHERED" {
			t.Fatalf("re-applied backfill = %+v", got)
		}
	}

	// One VERIFIED activation, and it is finished: the rollback is still
	// refused, and changes nothing.
	verified := newLegacyRow()
	if err := insertWithSnapshot(ctx, pool, verified, goodSnapshot()); err != nil {
		t.Fatal(err)
	}
	if _, err := legacyUpdate(ctx, pool, verified, "FAILED", 1); err != nil {
		t.Fatal(err)
	}
	err := runMigration(ctx, conn, down16)
	if err == nil || sqlState(err) != "23001" || !strings.Contains(err.Error(), "cannot be rolled back") {
		t.Fatalf("000016 down with a VERIFIED row = %v (SQLSTATE %s)", err, sqlState(err))
	}
	if !columnExists(t, ctx, pool, "carrier_verification") || !columnExists(t, ctx, pool, "carrier_codes_verified_at") {
		t.Fatal("the refused rollback dropped columns")
	}
	if got := readSnapshot(t, ctx, pool, verified.id); !sameSnapshot(got, goodSnapshot()) {
		t.Fatalf("the refused rollback changed the snapshot: %+v", got)
	}
	var triggers int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_trigger WHERE tgname = 'trg_order_activation_carrier_snapshot'`).Scan(&triggers); err != nil || triggers != 1 {
		t.Fatalf("the refused rollback removed the guard: %d (%v)", triggers, err)
	}

	// The rules hold as the files on disk define them.
	checkSnapshotRules(t, ctx, pool)
}
