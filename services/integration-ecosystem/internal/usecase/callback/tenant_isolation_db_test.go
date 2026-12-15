package callback_test

// Issue #71: two tenants, each with its own Nexus connector and callback
// endpoint (newHarness creates a fresh random tenant every call). A provider
// notification is authenticated by, filed under, matched within and
// deduplicated within the tenant of the endpoint it arrived at, and nothing
// one tenant's endpoint receives can complete, list or replay against the
// other's records.

import (
	"context"
	"net/http"
	"testing"

	domcb "zoikonex/integration-ecosystem/internal/domain/callback"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
)

func isoActivation(txn string) string {
	return `{"subscriber":{"msisdn":"2065550199","result":[{"result":"100","status":"SUCCESS"}]},
	         "requestType":"ActivateSubscriber","partner-transaction-id":"` + txn + `"}`
}

func completion(t *testing.T, h *harness, invID string) string {
	t.Helper()
	var outcome string
	if err := h.pool.QueryRow(context.Background(), `SELECT COALESCE(completed_outcome,'')
	      FROM integration.connector_invocations WHERE invocation_id = $1`, invID).Scan(&outcome); err != nil {
		t.Fatal(err)
	}
	return outcome
}

func received(t *testing.T, h *harness, ctx context.Context, connectorID string) []domcb.Received {
	t.Helper()
	got, err := h.uc.ListReceived(ctx, connectorID, 50)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestOneTenantsTokenCannotAuthenticateAtAnotherTenantsEndpoint(t *testing.T) {
	a, b := newHarness(t, nil), newHarness(t, nil)
	body := `{"msisdn":"4156200001","roamingCountry":"CN","requestType":"RoamingNotification"}`

	// Tenant A's secret presented at tenant B's endpoint, from an allowed
	// source: refused exactly like a wrong token, and nothing is filed under B.
	if r := b.send(body, mvnoc, a.token); r.Status != http.StatusUnauthorized {
		t.Fatalf("tenant A's token at tenant B's endpoint: %d", r.Status)
	}
	if got := received(t, b, b.ctx, b.connector); len(got) != 0 {
		t.Fatalf("a callback authenticated with another tenant's token was stored for B: %+v", got)
	}
	if refusals, err := b.repo.ListRefusals(b.ctx, b.connector); err != nil || len(refusals) != 0 {
		t.Fatalf("B's refusals = %+v, %v", refusals, err)
	}

	// Positive controls: each token works at its own endpoint.
	if r := a.send(body, mvnoc, a.token); r.Status != http.StatusOK {
		t.Fatalf("tenant A's own endpoint: %d", r.Status)
	}
	if r := b.send(body, mvnoc, b.token); r.Status != http.StatusOK {
		t.Fatalf("tenant B's own endpoint: %d", r.Status)
	}
}

func TestACallbackIsMatchedListedAndDeduplicatedOnlyWithinItsEndpointsTenant(t *testing.T) {
	a, b := newHarness(t, nil), newHarness(t, nil)
	const txn = "ZNISO71TXN0001" // the same provider transaction id in both tenants
	invB := b.pendingInvocation(t, txn)
	body := isoActivation(txn)

	// Arriving at A's endpoint, it cannot complete B's invocation: it is
	// stored for A, unmatched.
	if r := a.send(body, mvnoc, a.token); r.Status != http.StatusOK {
		t.Fatalf("A's endpoint: %d %s", r.Status, r.Body)
	}
	if got := completion(t, b, invB); got != "" {
		t.Fatalf("a callback at tenant A's endpoint completed tenant B's invocation: %q", got)
	}
	gotA := received(t, a, a.ctx, a.connector)
	if len(gotA) != 1 || gotA[0].Status != domcb.StatusUnmatched || gotA[0].MatchedInvocationID != "" {
		t.Fatalf("A's callbacks = %+v", gotA)
	}

	// The late matcher, run for B (as B's ledger would after writing a row
	// with this id), does not pick up A's waiting notification; run as A
	// against B's connector, it finds nothing.
	if err := a.uc.MatchPending(context.Background(), b.tenant, b.connector, txn); err != nil {
		t.Fatal(err)
	}
	if err := a.uc.MatchPending(context.Background(), a.tenant, b.connector, txn); err != nil {
		t.Fatal(err)
	}
	if got := completion(t, b, invB); got != "" {
		t.Fatalf("the late matcher completed B's invocation from A's notification: %q", got)
	}
	if gotA = received(t, a, a.ctx, a.connector); gotA[0].Status != domcb.StatusUnmatched {
		t.Fatalf("A's notification was consumed by B's late match: %+v", gotA[0])
	}

	// Replay protection is per tenant: the identical payload at B's endpoint
	// is B's first delivery, not a redelivery of A's, and completes B's
	// invocation.
	if r := b.send(body, mvnoc, b.token); r.Status != http.StatusOK {
		t.Fatalf("B's endpoint: %d %s", r.Status, r.Body)
	}
	if got := completion(t, b, invB); got != "SUCCESS" {
		t.Fatalf("B's own callback did not complete B's invocation: %q", got)
	}
	gotB := received(t, b, b.ctx, b.connector)
	if len(gotB) != 1 || gotB[0].Status != domcb.StatusApplied || gotB[0].MatchedInvocationID != invB || gotB[0].DeliveryCount != 1 {
		t.Fatalf("B's callbacks = %+v", gotB)
	}

	// A redelivery at A's endpoint counts against A's record only.
	if r := a.send(body, mvnoc, a.token); r.Status != http.StatusOK {
		t.Fatalf("A's redelivery: %d", r.Status)
	}
	if gotA = received(t, a, a.ctx, a.connector); len(gotA) != 1 || gotA[0].DeliveryCount != 2 || gotA[0].Status != domcb.StatusUnmatched {
		t.Fatalf("A's callbacks after redelivery = %+v", gotA)
	}
	if gotB = received(t, b, b.ctx, b.connector); len(gotB) != 1 || gotB[0].DeliveryCount != 1 {
		t.Fatalf("A's redelivery changed B's record: %+v", gotB)
	}

	// Neither tenant can list the other's notifications or refusals.
	if got := received(t, a, a.ctx, b.connector); len(got) != 0 {
		t.Fatalf("tenant A lists tenant B's callbacks: %+v", got)
	}
	if got := received(t, b, b.ctx, a.connector); len(got) != 0 {
		t.Fatalf("tenant B lists tenant A's callbacks: %+v", got)
	}
	if got, err := a.uc.ListRefusals(a.ctx, b.connector); err != nil || len(got) != 0 {
		t.Fatalf("tenant A lists tenant B's refusals: %+v %v", got, err)
	}

	// Positive control for the late matcher: A's own invocation with this id,
	// written after the notification, is completed by it.
	invA := a.pendingInvocation(t, txn)
	if err := a.uc.MatchPending(context.Background(), a.tenant, a.connector, txn); err != nil {
		t.Fatal(err)
	}
	if got := completion(t, a, invA); got != "SUCCESS" {
		t.Fatalf("A's late match did not complete A's own invocation: %q", got)
	}
	if gotA = received(t, a, context.WithValue(context.Background(), postgres.TenantIDKey, a.tenant), a.connector); gotA[0].MatchedInvocationID != invA {
		t.Fatalf("A's notification matched %q, want %q", gotA[0].MatchedInvocationID, invA)
	}
}
