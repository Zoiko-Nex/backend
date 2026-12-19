package postgres

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/fraud-risk/internal/domain/fraudcase"
)

// FCC SIM-change metrics (backend #196, migration 000003). Runs against a
// migrated database: INTEGRATION_TEST_DSN=postgres://... go test ./...
func TestSIMSwapMetrics(t *testing.T) {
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
	repo := NewFraudCaseRepository(pool)
	tenant, other := uuid.NewString(), uuid.NewString()
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM fraud.cases WHERE tenant_id IN ($1::uuid, $2::uuid)`, tenant, other)
	})
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	mk := func(tenantID, caseType, channel string, detected time.Time, confirmed *bool, remediation time.Duration) string {
		fc := &fraudcase.FraudCase{
			ID: uuid.NewString(), TenantID: tenantID, BrandID: uuid.NewString(), DataResidencyRegion: "us-east-1",
			CaseType: caseType, Status: fraudcase.StatusInvestigating, RiskScore: 50, RiskLevel: "MEDIUM", Priority: "P2",
			Version: 1, DetectedAt: detected, CreatedAt: detected, UpdatedAt: detected, ReportChannel: channel,
		}
		if err := repo.Create(ctx, fc); err != nil {
			t.Fatalf("create: %v", err)
		}
		if confirmed != nil {
			got, err := repo.GetByID(ctx, tenantID, fc.ID)
			if err != nil || got == nil || got.ReportChannel != channel {
				t.Fatalf("read back: %+v, %v", got, err)
			}
			resolved := detected.Add(remediation)
			got.Status, got.FraudConfirmed, got.ResolvedAt = fraudcase.StatusResolved, confirmed, &resolved
			if err := repo.Update(ctx, got); err != nil {
				t.Fatalf("update: %v", err)
			}
		}
		return fc.ID
	}
	yes, no := true, false
	a := mk(tenant, "SIM_SWAP_FRAUD", fraudcase.ReportChannelCustomer, start.Add(time.Hour), &yes, 2*time.Hour)
	b := mk(tenant, "SIM_SWAP_FRAUD", fraudcase.ReportChannelRuleEngine, start.Add(2*time.Hour), &yes, 4*time.Hour)
	c := mk(tenant, "SIM_SWAP_FRAUD", fraudcase.ReportChannelCustomer, start.Add(3*time.Hour), &no, time.Hour)
	d := mk(tenant, "SIM_SWAP_FRAUD", fraudcase.ReportChannelAgent, start.Add(4*time.Hour), nil, 0)
	mk(tenant, "SIM_SWAP_FRAUD", fraudcase.ReportChannelCustomer, start.AddDate(0, 1, 0), &yes, time.Hour) // next period
	mk(tenant, "USAGE_ABUSE", fraudcase.ReportChannelCustomer, start.Add(time.Hour), &yes, time.Hour)      // other type
	mk(other, "SIM_SWAP_FRAUD", fraudcase.ReportChannelCustomer, start.Add(time.Hour), &yes, time.Hour)    // other tenant

	m, err := repo.SIMSwapMetrics(ctx, tenant, start, start.AddDate(0, 1, 0))
	if err != nil {
		t.Fatal(err)
	}
	if m.CasesOpened != 4 || m.Complaints != 2 || m.ConfirmedFraudulent != 2 || m.Undecided != 1 {
		t.Fatalf("%+v", m)
	}
	if m.MeanRemediationSeconds == nil || *m.MeanRemediationSeconds != int64((3*time.Hour).Seconds()) {
		t.Fatalf("mean remediation %v, want 3 h over the two confirmed cases", m.MeanRemediationSeconds)
	}
	want := map[string]bool{a: true, b: true, c: true, d: true}
	for _, id := range m.CaseIDs {
		delete(want, id)
	}
	if len(want) != 0 || len(m.CaseIDs) != 4 {
		t.Fatalf("case ids %v", m.CaseIDs)
	}
	empty, err := repo.SIMSwapMetrics(ctx, tenant, start.AddDate(-1, 0, 0), start)
	if err != nil || empty.CasesOpened != 0 || empty.MeanRemediationSeconds != nil {
		t.Fatalf("empty period: %+v, %v", empty, err)
	}
}
