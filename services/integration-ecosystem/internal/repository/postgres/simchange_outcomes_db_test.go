package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"zoikonex/integration-ecosystem/internal/domain/invocation"
)

// FCC SIM-change outcomes (backend #196). Needs INTEGRATION_TEST_DSN migrated
// to the latest migration; skips without it.
func TestOutcomesForOperationsUsesTheFinalOutcome(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	tenant, other := uuid.NewString(), uuid.NewString()
	tctx := tenantCtx(tenant)
	conn := createTestConnector(t, pool, tenant)
	otherConn := createTestConnector(t, pool, other)
	ledger := NewInvocationRepository(pool)
	now := time.Now().UTC()

	write := func(tenantID, connectorID, operation, outcome string, at time.Time) string {
		t.Helper()
		r := &invocation.Record{InvocationID: uuid.NewString(), ConnectorID: connectorID, TenantID: tenantID,
			DataResidencyRegion: "us-east-1", OperationName: operation, ProviderName: "nexus", HTTPMethod: "PUT",
			RequestURL: "https://nexus.invalid/subscriber/sim_change", Attempts: 1, Outcome: outcome,
			IdempotencyKey: uuid.NewString(), CreatedAt: at}
		if err := ledger.Create(tenantCtx(tenantID), r); err != nil {
			t.Fatalf("create: %v", err)
		}
		return r.InvocationID
	}
	done := write(tenant, conn, "nexus_subscriber_sim_change", invocation.OutcomePending, now.Add(-time.Hour))
	if _, err := pool.Exec(ctx, `UPDATE integration.connector_invocations
		SET completed_outcome = 'SUCCESS', completion_final = TRUE WHERE invocation_id = $1::uuid`, done); err != nil {
		t.Fatal(err)
	}
	hold := write(tenant, conn, "nexus_subscriber_sim_change", invocation.OutcomePending, now.Add(-time.Hour))
	if _, err := pool.Exec(ctx, `UPDATE integration.connector_invocations
		SET completed_outcome = 'PROVIDER_ERROR', completion_final = FALSE WHERE invocation_id = $1::uuid`, hold); err != nil {
		t.Fatal(err)
	}
	refused := write(tenant, conn, "nexus_subscriber_sim_change", invocation.OutcomeRejected, now.Add(-time.Hour))
	write(tenant, conn, "nexus_subscriber_plan_change", invocation.OutcomeSuccess, now.Add(-time.Hour))   // other operation
	write(tenant, conn, "nexus_subscriber_sim_change", invocation.OutcomeSuccess, now.Add(-48*time.Hour)) // outside period
	write(other, otherConn, "nexus_subscriber_sim_change", invocation.OutcomeSuccess, now.Add(-time.Hour))

	rows, err := ledger.(interface {
		OutcomesForOperations(context.Context, string, []invocation.OperationRef, time.Time, time.Time) ([]invocation.OutcomeRow, error)
	}).OutcomesForOperations(tctx, tenant, []invocation.OperationRef{{ConnectorID: conn, OperationName: "nexus_subscriber_sim_change"}},
		now.Add(-24*time.Hour), now)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range rows {
		got[r.InvocationID] = r.Outcome
	}
	want := map[string]string{done: "SUCCESS", hold: "PENDING", refused: "REJECTED"}
	if len(got) != len(want) {
		t.Fatalf("rows %v", got)
	}
	for id, o := range want {
		if got[id] != o {
			t.Fatalf("%s: %q, want %q (all %v)", id, got[id], o, got)
		}
	}
}
