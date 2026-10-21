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
