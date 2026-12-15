package invocation

// Issue #71: an invocation is made as the authenticated tenant. Naming another
// tenant's connector reads as a connector that does not exist: no credential
// is used, nothing reaches the provider and nothing is written to the ledger
// or the DLQ. The connector repository fake filters by tenant, as the
// PostgreSQL repository does.

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"zoikonex/integration-ecosystem/internal/repository/postgres"
)

func TestInvokingAnotherTenantsConnectorIsNotFoundAndReachesNothing(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	ownedByB := activeConnector(srv.URL)
	h := newHarness(t, ownedByB, certifiedOp(true), Options{RequireCertification: true})
	asA := context.WithValue(context.Background(), postgres.TenantIDKey, "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")

	_, err := h.uc.Invoke(asA, Request{ConnectorID: ownedByB.ConnectorID, Operation: "calculate_tax",
		Body: []byte(`{"amount":"1.00"}`), IdempotencyKey: "iso-71"})
	if !errors.Is(err, ErrConnectorNotFound) {
		t.Fatalf("tenant A invoking tenant B's connector: err = %v, want ErrConnectorNotFound", err)
	}
	// Listing is scoped by the ledger's own tenant filter, covered against
	// PostgreSQL by TestTenantIsolationInvocationRecords.
	if got := atomic.LoadInt32(&calls); got != 0 || len(h.ledger.records) != 0 || len(h.dlq.enqueued) != 0 {
		t.Fatalf("a cross-tenant invocation had effects: %d provider calls, ledger %+v, dlq %+v",
			got, h.ledger.records, h.dlq.enqueued)
	}

	// Positive control: the owner's own call goes through.
	asB := context.WithValue(context.Background(), postgres.TenantIDKey, ownedByB.TenantID)
	if _, err := h.uc.Invoke(asB, Request{ConnectorID: ownedByB.ConnectorID, Operation: "calculate_tax",
		Body: []byte(`{"amount":"1.00"}`), IdempotencyKey: "iso-71"}); err != nil {
		t.Fatalf("the owning tenant's invocation: %v", err)
	}
	if got := atomic.LoadInt32(&calls); got != 1 || len(h.ledger.records) != 1 || h.ledger.records[0].TenantID != ownedByB.TenantID {
		t.Fatalf("the owning tenant's invocation: %d calls, ledger %+v", got, h.ledger.records)
	}
}
