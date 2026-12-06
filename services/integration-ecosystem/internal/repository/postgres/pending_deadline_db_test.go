package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"zoikonex/integration-ecosystem/internal/domain/capability"
	"zoikonex/integration-ecosystem/internal/domain/invocation"
	"zoikonex/integration-ecosystem/internal/scheduler"
	recon "zoikonex/integration-ecosystem/internal/usecase/reconciliation"
)

// Migration 000029 (#79): a PENDING write is reported once its operation's
// completion deadline has passed with no final callback, and never for an
// operation whose deadline the provider has not stated. Needs
// INTEGRATION_TEST_DSN migrated to at least 000029; skips without it.
func TestPlatformLegReportsOverduePendingWrites(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	tenant := uuid.NewString()
	tctx := tenantCtx(tenant)
	connector := createTestConnector(t, pool, tenant)
	ops := NewOperationRepository(pool)
	ledger := NewInvocationRepository(pool)

	register := func(name string, deadline *int) {
		t.Helper()
		now := time.Now().UTC()
		op := &capability.Operation{OperationID: uuid.NewString(), ConnectorID: connector, TenantID: tenant,
			OperationName: name, HTTPMethod: "PUT", PathTemplate: "/x", CertificationStatus: capability.CertUncertified,
			CompletionDeadlineSeconds: deadline, CreatedAt: now, UpdatedAt: now, Version: 1}
		if err := ops.Create(tctx, op); err != nil {
			t.Fatal(err)
		}
		got, err := ops.GetByID(tctx, op.OperationID)
		if err != nil || got == nil {
			t.Fatalf("read back %s: %v", name, err)
		}
		if (deadline == nil) != (got.CompletionDeadlineSeconds == nil) ||
			(deadline != nil && *got.CompletionDeadlineSeconds != *deadline) {
			t.Fatalf("%s deadline not stored: %v", name, got.CompletionDeadlineSeconds)
		}
	}
	tenMinutes := 600
	register("nexus_subscriber_deactivate", &tenMinutes)
	register("nexus_port_activate", nil) // provider has not stated one

	write := func(operation, outcome string, age time.Duration) string {
		t.Helper()
		r := &invocation.Record{
			InvocationID: uuid.NewString(), ConnectorID: connector, TenantID: tenant,
			DataResidencyRegion: "us-east-1", OperationName: operation,
			ProviderName: "nexus", HTTPMethod: "PUT", RequestURL: "https://nexus.invalid/a",
			Attempts: 1, Outcome: outcome, IdempotencyKey: uuid.NewString(),
			CreatedAt: time.Now().UTC().Add(-age),
		}
		if err := ledger.Create(tctx, r); err != nil {
			t.Fatal(err)
		}
		return r.InvocationID
	}
	overdue := write("nexus_subscriber_deactivate", invocation.OutcomePending, 30*time.Minute)
	held := write("nexus_subscriber_deactivate", invocation.OutcomePending, 40*time.Minute)
	completed := write("nexus_subscriber_deactivate", invocation.OutcomePending, 30*time.Minute)
	young := write("nexus_subscriber_deactivate", invocation.OutcomePending, 5*time.Minute)
	noDeadline := write("nexus_port_activate", invocation.OutcomePending, 30*time.Minute)
	succeeded := write("nexus_subscriber_deactivate", invocation.OutcomeSuccess, 30*time.Minute)

	if _, err := pool.Exec(ctx, `
		UPDATE integration.connector_invocations
		   SET completed_outcome = 'SUCCESS', completion_final = TRUE, completed_at = NOW()
		 WHERE invocation_id = $1::uuid`, completed); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		UPDATE integration.connector_invocations
		   SET completed_outcome = 'PROVIDER_REJECTED', completion_final = FALSE, completed_at = NOW()
		 WHERE invocation_id = $1::uuid`, held); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM integration.connector_invocations WHERE tenant_id = $1::uuid`, tenant)
		_, _ = pool.Exec(ctx, `DELETE FROM integration.connector_operations WHERE tenant_id = $1::uuid`, tenant)
	})

	now := time.Now().UTC()
	data, err := NewPlatformLegSource(pool).Fetch(ctx, scheduler.ProfileDef{TenantID: tenant}, now.Add(-time.Hour), now)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]string{}
	for _, e := range data.Exceptions {
		if e.Type == recon.ExceptionUnresolvedOutcome {
			found[e.SubjectReference] = e.Description
		}
	}
	if _, ok := found[overdue]; !ok {
		t.Errorf("overdue PENDING write not reported: %v", found)
	}
	if _, ok := found[held]; !ok {
		t.Errorf("held write past its deadline not reported: %v", found)
	}
	for name, id := range map[string]string{"completed": completed, "young": young,
		"no deadline": noDeadline, "succeeded": succeeded} {
		if _, ok := found[id]; ok {
			t.Errorf("%s invocation reported", name)
		}
	}

	// The next run's period starts where this one ended; the same rows are not
	// due in it, so they are judged once.
	again, err := NewPlatformLegSource(pool).Fetch(ctx, scheduler.ProfileDef{TenantID: tenant}, now, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range again.Exceptions {
		if e.SubjectReference == overdue || e.SubjectReference == held {
			t.Errorf("row judged twice: %s", e.SubjectReference)
		}
	}
}
