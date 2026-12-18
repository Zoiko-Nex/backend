package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/integration-ecosystem/internal/domain/invocation"
)

type invocationOperationReader struct {
	pool *pgxpool.Pool
}

// NewInvocationOperationReader reads what was recorded of a provider write by
// its Idempotency-Key. Read-only, and tenant-scoped on every table it touches.
// The key is found on the caller's connection first and otherwise on any other
// connection of the same tenant: "never sent" must mean never sent anywhere,
// not "not sent through the connection that resolves today".
func NewInvocationOperationReader(pool *pgxpool.Pool) invocation.OperationReader {
	return &invocationOperationReader{pool: pool}
}

func (r *invocationOperationReader) OperationByKey(ctx context.Context, connectorID, key string) (*invocation.Operation, error) {
	var op invocation.Operation
	err := r.pool.QueryRow(ctx, `
		SELECT k.connector_id::text, k.state, k.created_at, COALESCE(k.invocation_id::text, ''),
		       COALESCE(i.outcome, ''), COALESCE(i.provider_result_code, ''),
		       COALESCE(i.provider_transaction_id, ''), COALESCE(i.is_uat, FALSE),
		       COALESCE(i.completed_outcome, ''), COALESCE(i.completed_result_code, ''),
		       COALESCE(i.completion_final, FALSE), i.completed_at,
		       COALESCE(cb.payload_json->'subscriber'->>'iccidHmac', ''), COALESCE(cb.request_type, '')
		  FROM integration.invocation_idempotency_keys k
		  LEFT JOIN integration.connector_invocations i
		         ON i.tenant_id = k.tenant_id AND i.invocation_id = k.invocation_id
		  LEFT JOIN integration.provider_callbacks cb
		         ON cb.tenant_id = k.tenant_id AND cb.callback_id = i.completion_callback_id
		 WHERE k.tenant_id = $1 AND k.idempotency_key = $3
		 ORDER BY (k.connector_id = $2::uuid) DESC, k.created_at DESC
		 LIMIT 1`,
		GetTenantID(ctx), connectorID, key).Scan(
		&op.ConnectorID, &op.ClaimState, &op.ClaimedAt, &op.InvocationID,
		&op.Outcome, &op.ProviderResultCode, &op.ProviderTransactionID, &op.IsUAT,
		&op.CompletedOutcome, &op.CompletedResultCode, &op.CompletionFinal, &op.CompletedAt,
		&op.CallbackICCIDHMAC, &op.CallbackRequestType)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read provider operation: %w", err)
	}
	return &op, nil
}
