package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/integration-ecosystem/internal/domain/invocation"
)

type invocationKeyStore struct {
	pool *pgxpool.Pool
}

// NewInvocationKeyStore keeps one provider call per Idempotency-Key. It runs on
// the pool, like the ledger: a claim must outlive any surrounding transaction.
func NewInvocationKeyStore(pool *pgxpool.Pool) invocation.KeyStore {
	return &invocationKeyStore{pool: pool}
}

// Claim inserts the claim, or returns whoever got there first. The primary key
// is what makes this exclusive across replicas.
func (s *invocationKeyStore) Claim(ctx context.Context, connectorID, key, fingerprint string) (*invocation.KeyClaim, error) {
	tenantID := GetTenantID(ctx)
	// An existing claim can be released between our insert and our read; then
	// the key is free again and the insert is retried.
	for range 3 {
		tag, err := s.pool.Exec(ctx, `
			INSERT INTO integration.invocation_idempotency_keys
			    (tenant_id, connector_id, idempotency_key, request_fingerprint, state, correlation_id)
			VALUES ($1, $2, $3, $4, 'IN_FLIGHT', NULLIF($5, ''))
			ON CONFLICT (tenant_id, connector_id, idempotency_key) DO NOTHING`,
			tenantID, connectorID, key, fingerprint, GetCorrelationID(ctx))
		if err != nil {
			return nil, fmt.Errorf("claim idempotency key: %w", err)
		}
		if tag.RowsAffected() == 1 {
			return nil, nil
		}
		var c invocation.KeyClaim
		err = s.pool.QueryRow(ctx, `
			SELECT request_fingerprint, state, COALESCE(invocation_id::text, ''),
			       COALESCE(result_json::text, ''), COALESCE(error_message, ''), created_at
			FROM integration.invocation_idempotency_keys
			WHERE tenant_id = $1 AND connector_id = $2 AND idempotency_key = $3`,
			tenantID, connectorID, key).Scan(&c.Fingerprint, &c.State, &c.InvocationID, &c.ResultJSON, &c.ErrorMessage, &c.CreatedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read idempotency claim: %w", err)
		}
		if len(c.ResultJSON) == 0 {
			c.ResultJSON = nil
		}
		return &c, nil
	}
	return nil, errors.New("claim idempotency key: the key kept changing hands")
}

func (s *invocationKeyStore) Complete(ctx context.Context, connectorID, key, invocationID string, resultJSON []byte, errorMessage string) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE integration.invocation_idempotency_keys
		SET state = 'COMPLETED', invocation_id = $4::uuid, result_json = $5::jsonb,
		    error_message = NULLIF($6, ''), completed_at = NOW()
		WHERE tenant_id = $1 AND connector_id = $2 AND idempotency_key = $3 AND state = 'IN_FLIGHT'`,
		GetTenantID(ctx), connectorID, key, invocationID, string(resultJSON), errorMessage)
	if err != nil {
		return fmt.Errorf("complete idempotency claim: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return errors.New("complete idempotency claim: no claim in flight for this key")
	}
	return nil
}

func (s *invocationKeyStore) Release(ctx context.Context, connectorID, key string) error {
	_, err := s.pool.Exec(ctx, `
		DELETE FROM integration.invocation_idempotency_keys
		WHERE tenant_id = $1 AND connector_id = $2 AND idempotency_key = $3 AND state = 'IN_FLIGHT'`,
		GetTenantID(ctx), connectorID, key)
	if err != nil {
		return fmt.Errorf("release idempotency claim: %w", err)
	}
	return nil
}
