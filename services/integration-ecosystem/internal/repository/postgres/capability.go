package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/integration-ecosystem/internal/domain/capability"
)

type operationRepository struct {
	pool *pgxpool.Pool
}

func NewOperationRepository(pool *pgxpool.Pool) capability.OperationRepository {
	return &operationRepository{pool: pool}
}

const operationColumns = `
	operation_id, connector_id, tenant_id, operation_name, http_method, path_template,
	static_headers, COALESCE(timeout_ms,0), is_retryable, completion_deadline_seconds,
	certification_status, certified_at, COALESCE(certified_by,''),
	COALESCE(description,''), COALESCE(correlation_id,''),
	created_at, updated_at, version`

func (r *operationRepository) Create(ctx context.Context, o *capability.Operation) error {
	db := GetQueryer(ctx, r.pool)

	var headersJSON []byte
	if len(o.StaticHeaders) > 0 {
		var err error
		headersJSON, err = json.Marshal(o.StaticHeaders)
		if err != nil {
			return err
		}
	}

	_, err := db.Exec(ctx, `
		INSERT INTO integration.connector_operations (
			operation_id, connector_id, tenant_id, operation_name, http_method,
			path_template, static_headers, timeout_ms, is_retryable,
			certification_status, description, correlation_id,
			created_at, updated_at, version, completion_deadline_seconds
		) VALUES (
			$1::uuid, $2::uuid, $3::uuid, $4, $5,
			$6, $7::jsonb, NULLIF($8,0), $9,
			$10, NULLIF($11,''), NULLIF($12,''),
			$13, $14, $15, $16
		)`,
		o.OperationID, o.ConnectorID, o.TenantID, o.OperationName, o.HTTPMethod,
		o.PathTemplate, headersJSON, o.TimeoutMs, o.IsRetryable,
		o.CertificationStatus, o.Description, o.CorrelationID,
		o.CreatedAt, o.UpdatedAt, o.Version, o.CompletionDeadlineSeconds,
	)
	return err
}

// GetByName is the invocation hot path. Tenant comes from context so a caller
// cannot look up another tenant's operation by guessing a connector id.
func (r *operationRepository) GetByName(ctx context.Context, connectorID, operationName string) (*capability.Operation, error) {
	db := GetQueryer(ctx, r.pool)
	row := db.QueryRow(ctx, `
		SELECT `+operationColumns+`
		FROM integration.connector_operations
		WHERE connector_id = $1::uuid AND operation_name = $2 AND tenant_id = $3::uuid
	`, connectorID, operationName, GetTenantID(ctx))
	return scanOperation(row)
}

func (r *operationRepository) GetByID(ctx context.Context, operationID string) (*capability.Operation, error) {
	db := GetQueryer(ctx, r.pool)
	row := db.QueryRow(ctx, `
		SELECT `+operationColumns+`
		FROM integration.connector_operations
		WHERE operation_id = $1::uuid AND tenant_id = $2::uuid
	`, operationID, GetTenantID(ctx))
	return scanOperation(row)
}

func (r *operationRepository) ListByConnector(ctx context.Context, connectorID string) ([]capability.Operation, error) {
	db := GetQueryer(ctx, r.pool)
	rows, err := db.Query(ctx, `
		SELECT `+operationColumns+`
		FROM integration.connector_operations
		WHERE connector_id = $1::uuid AND tenant_id = $2::uuid
		ORDER BY operation_name
	`, connectorID, GetTenantID(ctx))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []capability.Operation
	for rows.Next() {
		o, err := scanOperation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *o)
	}
	return out, rows.Err()
}

func (r *operationRepository) Update(ctx context.Context, o *capability.Operation) error {
	db := GetQueryer(ctx, r.pool)

	var headersJSON []byte
	if len(o.StaticHeaders) > 0 {
		var err error
		headersJSON, err = json.Marshal(o.StaticHeaders)
		if err != nil {
			return err
		}
	}

	tag, err := db.Exec(ctx, `
		UPDATE integration.connector_operations SET
			http_method          = $1,
			path_template        = $2,
			static_headers       = $3::jsonb,
			timeout_ms           = NULLIF($4,0),
			is_retryable         = $5,
			certification_status = $6,
			certified_at         = $7,
			certified_by         = NULLIF($8,''),
			description          = NULLIF($9,''),
			updated_at           = $10,
			completion_deadline_seconds = $14,
			version              = version + 1
		WHERE operation_id = $11::uuid AND tenant_id = $12::uuid AND version = $13
	`,
		o.HTTPMethod, o.PathTemplate, headersJSON, o.TimeoutMs, o.IsRetryable,
		o.CertificationStatus, o.CertifiedAt, o.CertifiedBy, o.Description,
		time.Now().UTC(), o.OperationID, o.TenantID, o.Version, o.CompletionDeadlineSeconds,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errors.New("operation update failed: record not found or version conflict")
	}
	o.Version++
	return nil
}

func (r *operationRepository) Delete(ctx context.Context, operationID string) error {
	db := GetQueryer(ctx, r.pool)
	tag, err := db.Exec(ctx, `
		DELETE FROM integration.connector_operations
		WHERE operation_id = $1::uuid AND tenant_id = $2::uuid
	`, operationID, GetTenantID(ctx))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errors.New("operation not found")
	}
	return nil
}

func scanOperation(s scanner) (*capability.Operation, error) {
	o := &capability.Operation{}
	var headersJSON []byte
	var certifiedAt *time.Time

	err := s.Scan(
		&o.OperationID, &o.ConnectorID, &o.TenantID, &o.OperationName, &o.HTTPMethod,
		&o.PathTemplate, &headersJSON, &o.TimeoutMs, &o.IsRetryable, &o.CompletionDeadlineSeconds,
		&o.CertificationStatus, &certifiedAt, &o.CertifiedBy,
		&o.Description, &o.CorrelationID,
		&o.CreatedAt, &o.UpdatedAt, &o.Version,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	o.CertifiedAt = certifiedAt
	if len(headersJSON) > 0 {
		var h map[string]string
		if err := json.Unmarshal(headersJSON, &h); err == nil {
			o.StaticHeaders = h
		}
	}
	return o, nil
}
