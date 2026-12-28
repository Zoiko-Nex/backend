package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/integration-ecosystem/internal/domain/invocation"
)

type invocationRepository struct {
	pool *pgxpool.Pool
}

func NewInvocationRepository(pool *pgxpool.Pool) invocation.Repository {
	return &invocationRepository{pool: pool}
}

const invocationColumns = `
	invocation_id, connector_id, tenant_id, brand_id, data_residency_region,
	operation_name, provider_name, http_method, request_url, request_bytes,
	COALESCE(response_status,0), response_bytes, attempts, duration_ms,
	outcome, COALESCE(error_summary,''), COALESCE(dlq_id::text,''),
	COALESCE(idempotency_key,''), COALESCE(correlation_id,''), created_at,
	COALESCE(provider_result_code,''), COALESCE(provider_result_class,''),
	COALESCE(provider_warning_codes, '{}'), COALESCE(provider_transaction_id,''), is_uat`

// Create writes the ledger row. It runs on the pool rather than the ambient
// transaction: the record must survive even when the surrounding unit of work
// rolls back, because "we called the provider and it failed" is exactly the fact
// worth keeping when the caller's transaction is abandoned.
func (r *invocationRepository) Create(ctx context.Context, rec *invocation.Record) error {
	_, err := r.pool.Exec(ctx, `
		INSERT INTO integration.connector_invocations (
			invocation_id, connector_id, tenant_id, brand_id, data_residency_region,
			operation_name, provider_name, http_method, request_url, request_bytes,
			response_status, response_bytes, attempts, duration_ms,
			outcome, error_summary, dlq_id, idempotency_key, correlation_id, created_at,
			provider_result_code, provider_result_class, provider_warning_codes, provider_transaction_id,
			is_uat
		) VALUES (
			$1::uuid, $2::uuid, $3::uuid, COALESCE(NULLIF($4,'')::uuid,'00000000-0000-0000-0000-000000000000'::uuid), $5,
			$6, $7, $8, $9, $10,
			NULLIF($11,0), $12, $13, $14,
			$15, NULLIF($16,''), NULLIF($17,'')::uuid, NULLIF($18,''), NULLIF($19,''), $20,
			NULLIF($21,''), NULLIF($22,''), $23, NULLIF($24,''),
			$25
		)`,
		rec.InvocationID, rec.ConnectorID, rec.TenantID, rec.BrandID, rec.DataResidencyRegion,
		rec.OperationName, rec.ProviderName, rec.HTTPMethod, rec.RequestURL, rec.RequestBytes,
		rec.ResponseStatus, rec.ResponseBytes, rec.Attempts, rec.DurationMs,
		rec.Outcome, rec.ErrorSummary, rec.DLQID, rec.IdempotencyKey, rec.CorrelationID, rec.CreatedAt,
		rec.ProviderResultCode, rec.ProviderResultClass, warningCodesOrNil(rec.ProviderWarningCodes), rec.ProviderTransactionID,
		rec.IsUAT,
	)
	return err
}

func (r *invocationRepository) List(ctx context.Context, connectorID string, limit int) ([]invocation.Record, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}

	query := `SELECT ` + invocationColumns + `
		FROM integration.connector_invocations
		WHERE tenant_id = $1::uuid`
	args := []any{GetTenantID(ctx)}
	if connectorID != "" {
		query += ` AND connector_id = $2::uuid`
		args = append(args, connectorID)
	}
	query += ` ORDER BY created_at DESC LIMIT ` + itoa(limit)

	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []invocation.Record
	for rows.Next() {
		rec, err := scanInvocation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *rec)
	}
	return out, rows.Err()
}

// NewInvocationSuccessFinder reads the ledger for proof that an operation worked.
func NewInvocationSuccessFinder(pool *pgxpool.Pool) *invocationRepository {
	return &invocationRepository{pool: pool}
}

// LatestSuccess returns the newest SUCCESS of one operation, or of any
// operation when operationName is empty; nil if there is none.
func (r *invocationRepository) LatestSuccess(ctx context.Context, connectorID, operationName string) (*invocation.Record, error) {
	return scanInvocation(r.pool.QueryRow(ctx, `SELECT `+invocationColumns+`
		FROM integration.connector_invocations
		WHERE tenant_id = $1::uuid AND connector_id = $2::uuid AND ($3 = '' OR operation_name = $3) AND outcome = $4
		ORDER BY created_at DESC LIMIT 1`,
		GetTenantID(ctx), connectorID, operationName, invocation.OutcomeSuccess))
}

func scanInvocation(s scanner) (*invocation.Record, error) {
	rec := &invocation.Record{}
	err := s.Scan(
		&rec.InvocationID, &rec.ConnectorID, &rec.TenantID, &rec.BrandID, &rec.DataResidencyRegion,
		&rec.OperationName, &rec.ProviderName, &rec.HTTPMethod, &rec.RequestURL, &rec.RequestBytes,
		&rec.ResponseStatus, &rec.ResponseBytes, &rec.Attempts, &rec.DurationMs,
		&rec.Outcome, &rec.ErrorSummary, &rec.DLQID,
		&rec.IdempotencyKey, &rec.CorrelationID, &rec.CreatedAt,
		&rec.ProviderResultCode, &rec.ProviderResultClass, &rec.ProviderWarningCodes, &rec.ProviderTransactionID,
		&rec.IsUAT,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return rec, nil
}

// warningCodesOrNil stores no warnings as NULL rather than an empty array, so
// "the provider attached warnings" is a simple IS NOT NULL.
func warningCodesOrNil(codes []string) any {
	if len(codes) == 0 {
		return nil
	}
	return codes
}

// OutcomesForOperations reads the ledger rows of the given operations created
// in [from, to), with each row's final outcome: the outcome a provider callback
// completed it with when that is final, else the recorded one. FCC SIM-change
// record (backend #196).
func (r *invocationRepository) OutcomesForOperations(ctx context.Context, tenantID string, ops []invocation.OperationRef, from, to time.Time) ([]invocation.OutcomeRow, error) {
	connectors := make([]string, len(ops))
	names := make([]string, len(ops))
	for i, op := range ops {
		connectors[i], names[i] = op.ConnectorID, op.OperationName
	}
	rows, err := r.pool.Query(ctx, `
		SELECT i.invocation_id::text,
		       CASE WHEN i.completion_final AND i.completed_outcome IS NOT NULL THEN i.completed_outcome ELSE i.outcome END,
		       COALESCE(i.error_summary, '')
		FROM integration.connector_invocations i
		JOIN unnest($2::uuid[], $3::text[]) AS o(connector_id, operation_name)
		  ON o.connector_id = i.connector_id AND o.operation_name = i.operation_name
		WHERE i.tenant_id = $1::uuid AND i.created_at >= $4 AND i.created_at < $5
		ORDER BY i.created_at`, tenantID, connectors, names, from, to)
	if err != nil {
		return nil, fmt.Errorf("sim change outcomes: %w", err)
	}
	defer rows.Close()
	var out []invocation.OutcomeRow
	for rows.Next() {
		var row invocation.OutcomeRow
		if err := rows.Scan(&row.InvocationID, &row.Outcome, &row.ErrorSummary); err != nil {
			return nil, fmt.Errorf("sim change outcomes scan: %w", err)
		}
		out = append(out, row)
	}
	return out, rows.Err()
}
