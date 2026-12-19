package postgres

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/usage-ingestion-mediation/internal/domain/carrierusage"
)

// Carrier usage snapshots (migration 000006). Needs INTEGRATION_TEST_DSN
// pointing at a migrated database; skips without it.
func TestCarrierUsageLatestSnapshot(t *testing.T) {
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
	const tenant, other = "cccccccc-0000-0000-0000-000000000001", "cccccccc-0000-0000-0000-000000000002"
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM usage.carrier_usage_snapshots WHERE tenant_id IN ($1, $2)`, tenant, other)
	})
	repo := NewCarrierUsageRepository(pool)
	at := time.Date(2026, 12, 19, 7, 0, 0, 0, time.UTC)
	mk := func(tenantID string, readAt time.Time, used string) *carrierusage.Snapshot {
		s := &carrierusage.Snapshot{TenantID: tenantID, MSISDN: "5553335555", ICCIDLast4: "6664", Provider: "nexus",
			ReadAt: readAt, Buckets: []carrierusage.Bucket{{Category: "DATA", Scope: "HOME",
				Used: carrierusage.Quantity{Amount: used, Unit: "MB"}}}}
		if err := repo.Create(ctx, s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	mk(tenant, at, "100")
	newest := mk(tenant, at.Add(time.Hour), "511.857")
	mk(other, at.Add(2*time.Hour), "999")

	got, err := repo.Latest(ctx, tenant, "5553335555")
	if err != nil || got == nil || got.SnapshotID != newest.SnapshotID || got.Buckets[0].Used.Amount != "511.857" {
		t.Fatalf("%+v %v", got, err)
	}
	if none, _ := repo.Latest(ctx, tenant, "5550000000"); none != nil {
		t.Fatal("another line's usage was returned")
	}
}
