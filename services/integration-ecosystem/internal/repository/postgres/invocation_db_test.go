package postgres

import (
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"zoikonex/integration-ecosystem/internal/domain/invocation"
)

// The ledger must accept the outcomes migration 000023 added and round-trip
// what the provider said, or an operator reading it sees a bare HTTP 200.
func TestInvocationLedgerRecordsProviderAnswer(t *testing.T) {
	pool := testPool(t)
	repo := NewInvocationRepository(pool)
	tenant := uuid.NewString()
	ctx := tenantCtx(tenant)
	connector := createTestConnector(t, pool, tenant)

	for _, outcome := range []string{
		invocation.OutcomePending, invocation.OutcomeProviderRejected, invocation.OutcomeOutcomeUnknown,
	} {
		rec := &invocation.Record{
			InvocationID: uuid.NewString(), ConnectorID: connector, TenantID: tenant,
			DataResidencyRegion: "us-east-1", OperationName: "nexus_subscriber_sim",
			ProviderName: "nexus", HTTPMethod: "PUT", RequestURL: "https://nexus.invalid/subscriber/sim",
			ResponseStatus: 200, Attempts: 1, Outcome: outcome, CreatedAt: time.Now().UTC(),
			ProviderResultCode: "GENS-0013", ProviderResultClass: "BUSINESS_REJECTION",
			ProviderWarningCodes:  []string{"GENS-0268"},
			ProviderTransactionID: "ZN" + uuid.NewString()[:8],
		}
		if err := repo.Create(ctx, rec); err != nil {
			t.Fatalf("outcome %s refused by the ledger: %v", outcome, err)
		}
	}

	got, err := repo.List(ctx, connector, 10)
	if err != nil || len(got) != 3 {
		t.Fatalf("list = %d rows, %v", len(got), err)
	}
	r := got[0]
	if r.ProviderResultCode != "GENS-0013" || r.ProviderResultClass != "BUSINESS_REJECTION" ||
		!reflect.DeepEqual(r.ProviderWarningCodes, []string{"GENS-0268"}) || r.ProviderTransactionID == "" {
		t.Fatalf("provider answer not round-tripped: %+v", r)
	}
}

// Evidence for a UAT sign-off must be this tenant's own newest success.
func TestLatestSuccess(t *testing.T) {
	pool := testPool(t)
	repo := NewInvocationRepository(pool)
	tenant, other := uuid.NewString(), uuid.NewString()
	connector := createTestConnector(t, pool, tenant)
	finder := NewInvocationSuccessFinder(pool)
	find := func(tenantID, op string) *invocation.Record {
		t.Helper()
		rec, err := finder.LatestSuccess(tenantCtx(tenantID), connector, op)
		if err != nil {
			t.Fatal(err)
		}
		return rec
	}
	if find(tenant, "nexus_device_sim") != nil {
		t.Fatal("found evidence in an empty ledger")
	}
	now := time.Now().UTC()
	ids := []string{uuid.NewString(), uuid.NewString(), uuid.NewString()}
	for i, outcome := range []string{invocation.OutcomeSuccess, invocation.OutcomeSuccess, invocation.OutcomeProviderError} {
		if err := repo.Create(tenantCtx(tenant), &invocation.Record{
			InvocationID: ids[i], ConnectorID: connector, TenantID: tenant, DataResidencyRegion: "us-east-1",
			OperationName: "nexus_device_sim", ProviderName: "nexus", HTTPMethod: "POST",
			RequestURL: "https://nexus.invalid/device/sim", Attempts: 1, Outcome: outcome,
			CreatedAt: now.Add(time.Duration(i) * time.Second),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if got := find(tenant, "nexus_device_sim"); got == nil || got.InvocationID != ids[1] {
		t.Fatalf("got %+v, want the newest success", got)
	}
	if got := find(tenant, ""); got == nil || got.InvocationID != ids[1] {
		t.Fatalf("any operation: got %+v, want the newest success", got)
	}
	if find(other, "") != nil {
		t.Fatal("another tenant's success was returned for any operation")
	}
	if find(tenant, "other") != nil || find(other, "nexus_device_sim") != nil {
		t.Fatal("evidence leaked across operations or tenants")
	}
}
