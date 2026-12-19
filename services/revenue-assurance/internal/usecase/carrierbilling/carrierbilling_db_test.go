package carrierbilling

import (
	"context"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	pgstore "zoikonex/revenue-assurance/internal/repository/postgres"
	leakageUC "zoikonex/revenue-assurance/internal/usecase/leakage"
	reconciliationUC "zoikonex/revenue-assurance/internal/usecase/reconciliation"
)

// A run by a caller whose token has no brand is recorded (migration 000002,
// and the empty-brand fix). Needs INTEGRATION_TEST_DSN; skips without it.
func TestRunIsRecordedWithCasesAgainstPostgres(t *testing.T) {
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
	tenant, brand := uuid.NewString(), uuid.NewString()
	tx, ob := pgstore.NewTxManager(pool), pgstore.NewOutboxRepository(pool)
	runs := reconciliationUC.NewReconciliationUsecase(pgstore.NewReconciliationRunRepository(pool), ob, tx)
	cases := leakageUC.NewLeakageCaseUsecase(pgstore.NewLeakageCaseRepository(pool), ob, tx)
	lines := &fakeLines{pages: [][]BilledLine{{
		{ActivationID: uuid.NewString(), BrandID: brand, MSISDN: "1", PlanReference: "DXM0001"},
		{ActivationID: uuid.NewString(), BrandID: brand, MSISDN: "2", PlanReference: "DXM0001"},
	}}}
	carrier := fakeCarrier{"1": {State: "ACTIVE", PlanReference: "DXM0002"}, "2": {State: "DEACTIVATED"}}
	res, err := New(lines, carrier, runs, cases).Run(ctx, tenant, "", "ra@x")
	if err != nil {
		t.Fatal(err)
	}
	var status, runType string
	var mismatched int64
	if err := pool.QueryRow(ctx, `SELECT status, run_type, records_mismatched FROM assurance.reconciliation_runs WHERE run_id = $1::uuid`,
		res.RunID).Scan(&status, &runType, &mismatched); err != nil {
		t.Fatalf("run not stored: %v", err)
	}
	var n int
	_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM assurance.leakage_cases WHERE run_id = $1::uuid
		AND leakage_type IN ('CARRIER_PLAN_MISMATCH','BILLED_LINE_NOT_LIVE')`, res.RunID).Scan(&n)
	if status != "COMPLETED" || runType != "CARRIER_TO_BILLING" || mismatched != 2 || n != 2 {
		t.Fatalf("status %s type %s mismatched %d cases %d", status, runType, mismatched, n)
	}
}
