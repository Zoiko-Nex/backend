package simimport

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	dom "zoikonex/order-management-provisioning/internal/domain/simimport"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	ucactivation "zoikonex/order-management-provisioning/internal/usecase/activation"
)

// End to end against PostgreSQL (migrations 000008 and 000009): a batch is
// staged, approved, and its accepted SIMs land in ordering.sim_records through
// the real SIM import. Needs INTEGRATION_TEST_DSN; skips without it.
func TestBatchIsStagedThenPublishedIntoStock(t *testing.T) {
	dsn := os.Getenv("INTEGRATION_TEST_DSN")
	if dsn == "" {
		t.Skip("INTEGRATION_TEST_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tenant, other, brand := uuid.NewString(), uuid.NewString(), uuid.NewString()
	t.Cleanup(func() {
		c := context.Background()
		_, _ = pool.Exec(c, `DELETE FROM ordering.sim_import_rows WHERE tenant_id IN ($1::uuid, $2::uuid)`, tenant, other)
		_, _ = pool.Exec(c, `DELETE FROM ordering.sim_import_batches WHERE tenant_id IN ($1::uuid, $2::uuid)`, tenant, other)
		_, _ = pool.Exec(c, `DELETE FROM ordering.sim_records WHERE tenant_id IN ($1::uuid, $2::uuid)`, tenant, other)
		_, _ = pool.Exec(c, `DELETE FROM ordering.outbox WHERE aggregate_type = 'SIMImportBatch'`)
	})
	// sim_records keeps its rows (soft delete only), so every run uses fresh
	// ICCIDs instead of relying on the cleanup.
	prefix := fmt.Sprintf("8901240199%08d", rand.Intn(100000000))
	iccid := func(n int) string { return fmt.Sprintf("%s%02d", prefix, n) }
	held := iccid(1)
	if _, err := pool.Exec(ctx, `INSERT INTO ordering.sim_records (tenant_id, brand_id, iccid, sim_type, status)
		VALUES ($1::uuid, $2::uuid, $3, 'ESIM', 'INVENTORY')`, other, brand, held); err != nil {
		t.Fatalf("seed other tenant's SIM: %v", err)
	}

	tx := pgstore.NewTxManager(pool)
	activationRepo := pgstore.NewActivationRepository(pool)
	repo := pgstore.NewSIMImportRepository(pool)
	u := New(Deps{Repo: repo, Publisher: ucactivation.New(ucactivation.Deps{Repo: activationRepo, Tx: tx}),
		Ownership: activationRepo, Outbox: pgstore.NewOutboxRepository(pool), Tx: tx})

	b, _, err := u.Stage(ctx, StageInput{TenantID: tenant, BrandID: brand, BatchReference: "mvnoc-test-" + tenant[:8],
		SourceAccount: "ZM USA", SourceFileName: "sims.csv", SourceFileSHA256: "a3f10000000000000000000000000000000000000000000000000000000000ab",
		SnapshotAt: time.Now(), Actor: "ops@x", Rows: []dom.SourceRow{
			{ICCID: iccid(2), SIMType: "ESIM", EID: "89049032000000000000000000000002"},
			{ICCID: iccid(3), SIMType: "PHYSICAL"},
			{ICCID: held, SIMType: "ESIM"},
			{ICCID: iccid(2), SIMType: "ESIM"},
			{ICCID: "not-an-iccid", SIMType: "ESIM"},
		}})
	if err != nil {
		t.Fatal(err)
	}
	if b.TotalRows != 5 || b.AcceptedRows != 2 || b.QuarantinedRows != 2 || b.DuplicateRows != 1 {
		t.Fatalf("totals %+v", b)
	}
	var stock int
	_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM ordering.sim_records WHERE tenant_id = $1::uuid`, tenant).Scan(&stock)
	if stock != 0 {
		t.Fatal("staging put SIMs into stock")
	}
	quarantined, err := u.Rows(ctx, tenant, b.BatchID, "QUARANTINED", 10, 0)
	if err != nil || len(quarantined) != 2 || quarantined[0].Reason != dom.ReasonOtherTenant || quarantined[1].Reason != dom.ReasonInvalidICCID ||
		quarantined[1].ICCID != "not-an-iccid" {
		t.Fatalf("quarantined %+v %v", quarantined, err)
	}

	got, err := u.Approve(ctx, tenant, b.BatchID, b.Version, "counts match the MVNO-C portal", "lead@x")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != dom.StatusApproved || *got.PublishedRows != 2 || *got.AlreadyHeldRows != 0 || *got.RefusedOtherTenant != 0 {
		t.Fatalf("decision %+v", got)
	}
	rows, err := pool.Query(ctx, `SELECT iccid, sim_type, status, provider_verification, import_batch_ref, eid
		FROM ordering.sim_records WHERE tenant_id = $1::uuid ORDER BY iccid`, tenant)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var iccid, simType, status, verification, ref, eid string
		if err := rows.Scan(&iccid, &simType, &status, &verification, &ref, &eid); err != nil {
			t.Fatal(err)
		}
		if status != "INVENTORY" || verification != "UNVERIFIED" || ref != b.BatchReference {
			t.Fatalf("%s: %s %s %s", iccid, status, verification, ref)
		}
		n++
	}
	if n != 2 {
		t.Fatalf("%d SIMs in stock, want 2", n)
	}
	if _, err := u.Reject(ctx, tenant, b.BatchID, got.Version, "too late", "lead@x"); err != dom.ErrNotStaged {
		t.Fatalf("decide twice: %v", err)
	}
}
