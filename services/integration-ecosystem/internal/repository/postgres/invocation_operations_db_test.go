package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"zoikonex/integration-ecosystem/internal/domain/callback"
	"zoikonex/integration-ecosystem/internal/domain/invocation"
)

// The activation-status read: a write's claim, its ledger row and the provider
// notification that completed it, found by Idempotency-Key — for the caller's
// own tenant only, on any of its connections.
func TestActivationOperationIsReadByKeyWithItsCompletionAndOnlyByItsTenant(t *testing.T) {
	pool, a, b := twoTenants(t)
	ctx := context.Background()
	reader := NewInvocationOperationReader(pool)
	keys := NewInvocationKeyStore(pool)
	ledger := NewInvocationRepository(pool)
	key := "prov-" + uuid.NewString()

	// Nothing claimed: nothing reached the provider.
	if op, err := reader.OperationByKey(a.ctx, a.nexus, key); err != nil || op != nil {
		t.Fatalf("unclaimed key = %+v, %v", op, err)
	}

	// Claimed and in flight.
	if c, err := keys.Claim(a.ctx, a.nexus, key, "fp"); err != nil || c != nil {
		t.Fatalf("claim = %+v, %v", c, err)
	}
	op, err := reader.OperationByKey(a.ctx, a.nexus, key)
	if err != nil || op == nil || op.ClaimState != invocation.KeyInFlight || op.InvocationID != "" || op.ClaimedAt.IsZero() {
		t.Fatalf("in-flight claim = %+v, %v", op, err)
	}

	// Sent, answered PENDING, claim completed.
	invID, txn := uuid.NewString(), "ZN"+uuid.NewString()[:20]
	if err := ledger.Create(a.ctx, &invocation.Record{
		InvocationID: invID, ConnectorID: a.nexus, TenantID: a.id, DataResidencyRegion: "us-east-1",
		OperationName: "nexus_subscriber_sim", ProviderName: "nexus", HTTPMethod: "PUT",
		RequestURL: "https://nexus.invalid/subscriber/sim", ResponseStatus: 200, Attempts: 1,
		Outcome: invocation.OutcomePending, ProviderResultCode: "100", ProviderTransactionID: txn,
		IsUAT: true, CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := keys.Complete(a.ctx, a.nexus, key, invID, []byte(`{}`), ""); err != nil {
		t.Fatal(err)
	}
	op, err = reader.OperationByKey(a.ctx, a.nexus, key)
	if err != nil || op.ClaimState != invocation.KeyCompleted || op.InvocationID != invID ||
		op.Outcome != invocation.OutcomePending || op.ProviderTransactionID != txn || !op.IsUAT ||
		op.CompletionFinal || op.CallbackICCIDHMAC != "" {
		t.Fatalf("completed claim = %+v, %v", op, err)
	}

	// The provider's notification completes it; its ICCID HMAC comes with it.
	endpoint, callbackID := uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(ctx, `
		INSERT INTO integration.provider_callback_endpoints
		    (callback_endpoint_id, tenant_id, brand_id, data_residency_region, connector_id, token_hash,
		     port_out_unavailable_code, redelivery_window_seconds, created_by, updated_by)
		VALUES ($1, $2, $3, 'us-east-1', $4, 'h', '6P', 60, 'test', 'test')`,
		endpoint, a.id, uuid.Nil.String(), a.nexus); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO integration.provider_callbacks
		    (callback_id, tenant_id, brand_id, data_residency_region, connector_id, callback_endpoint_id,
		     request_type, provider_transaction_id, payload_digest, payload_json, outcome, outcome_final,
		     status, created_by, updated_by)
		VALUES ($1, $2, $3, 'us-east-1', $4, $5, 'activate_subscriber', $6, 'd',
		        '{"subscriber":{"iccidHmac":"abc123","iccidLast4":"9012"}}', 'SUCCESS', TRUE,
		        'APPLIED', 'test', 'test')`,
		callbackID, a.id, uuid.Nil.String(), a.nexus, endpoint, txn); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM integration.provider_callbacks WHERE callback_id = $1`, callbackID)
		_, _ = pool.Exec(ctx, `DELETE FROM integration.provider_callback_endpoints WHERE callback_endpoint_id = $1`, endpoint)
		_, _ = pool.Exec(ctx, `DELETE FROM integration.connector_invocations WHERE invocation_id = $1`, invID)
		_, _ = pool.Exec(ctx, `DELETE FROM integration.invocation_idempotency_keys WHERE idempotency_key = $1`, key)
	})
	cbRepo := NewCallbackRepository(pool)
	if _, err := cbRepo.Complete(a.ctx, callback.Completion{ConnectorID: a.nexus, ProviderTransactionID: txn,
		Outcome: invocation.OutcomeSuccess, ResultCode: "00", Final: true, CallbackID: callbackID}); err != nil {
		t.Fatal(err)
	}
	op, err = reader.OperationByKey(a.ctx, a.nexus, key)
	if err != nil || !op.CompletionFinal || op.CompletedOutcome != invocation.OutcomeSuccess ||
		op.CompletedResultCode != "00" || op.CompletedAt == nil || op.CallbackICCIDHMAC != "abc123" ||
		op.CallbackRequestType != "activate_subscriber" || op.ConnectorID != a.nexus {
		t.Fatalf("completed by notification = %+v, %v", op, err)
	}

	// Another tenant, the same key and even the same connector id: nothing.
	for _, conn := range []string{a.nexus, b.nexus} {
		if op, err := reader.OperationByKey(b.ctx, conn, key); err != nil || op != nil {
			t.Fatalf("tenant B read tenant A's operation via %s: %+v, %v", conn, op, err)
		}
	}
	// The same tenant through another connection: the write is still found,
	// with the connection it was sent through, so it never reads as unsent.
	if op, err := reader.OperationByKey(a.ctx, a.bt, key); err != nil || op == nil || op.ConnectorID != a.nexus ||
		op.InvocationID != invID {
		t.Fatalf("other connector = %+v, %v", op, err)
	}
}
