package postgres

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	"zoikonex/integration-ecosystem/internal/domain/manualchange"
)

// Manual provider-portal changes (migration 000037). Needs INTEGRATION_TEST_DSN
// migrated to the latest migration; skips without it.
func TestManualChangeBlocksItsLineUntilReconciled(t *testing.T) {
	pool := testPool(t)
	tenant, other := uuid.NewString(), uuid.NewString()
	ctx, otherCtx := tenantCtx(tenant), tenantCtx(other)
	conn := createTestConnector(t, pool, tenant)
	repo := NewManualChangeRepository(pool)
	key := guardrail.SubscriberKey{Type: guardrail.IdentifierMSISDN, HMAC: "a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90", Last4: "5555"}
	otherLine := guardrail.SubscriberKey{Type: guardrail.IdentifierMSISDN, HMAC: "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff", Last4: "0000"}

	c := &manualchange.Change{TenantID: tenant, ConnectorID: conn, MSISDN: &key, Operation: "SUSPEND",
		IncidentReference: "INC-42", Reason: "carrier fraud hold", PerformedBy: "agent@mvnoc",
		PerformedAt: time.Now().Add(-time.Hour), CreatedBy: "ops"}
	if err := repo.Create(ctx, c); err != nil {
		t.Fatal(err)
	}
	if open, err := repo.OpenOnLine(ctx, conn, []guardrail.SubscriberKey{otherLine, key}); err != nil || !open {
		t.Fatalf("open change not found: %v %v", open, err)
	}
	if open, _ := repo.OpenOnLine(ctx, conn, []guardrail.SubscriberKey{otherLine}); open {
		t.Fatal("another line is blocked")
	}
	if open, _ := repo.OpenOnLine(otherCtx, conn, []guardrail.SubscriberKey{key}); open {
		t.Fatal("another tenant sees the change")
	}
	got, err := repo.Get(ctx, tenant, c.ChangeID)
	if err != nil || got.MSISDN == nil || got.MSISDN.HMAC != key.HMAC || got.MSISDNLast4 != "5555" || got.ICCID != nil {
		t.Fatalf("%+v %v", got, err)
	}
	now := time.Now()
	got.ReconciledAt, got.ReconciledBy, got.CarrierState = &now, "ops", "SUSPENDED"
	got.ReconcileInvocationID = uuid.NewString()
	if err := repo.Reconcile(ctx, got); err != nil {
		t.Fatal(err)
	}
	if err := repo.Reconcile(ctx, got); !errors.Is(err, manualchange.ErrNotOpen) {
		t.Fatalf("reconcile twice: %v", err)
	}
	if open, _ := repo.OpenOnLine(ctx, conn, []guardrail.SubscriberKey{key}); open {
		t.Fatal("a reconciled change still blocks the line")
	}
	list, err := repo.List(ctx, tenant, manualchange.StatusReconciled, 10)
	if err != nil || len(list) != 1 || list[0].CarrierState != "SUSPENDED" {
		t.Fatalf("%+v %v", list, err)
	}
}
