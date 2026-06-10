package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/order-management-provisioning/internal/domain/provisioning"
)

type provisioningRepository struct {
	pool *pgxpool.Pool
}

func NewProvisioningRepository(pool *pgxpool.Pool) provisioning.ProvisioningRepository {
	return &provisioningRepository{pool: pool}
}

func (r *provisioningRepository) Create(ctx context.Context, p *provisioning.ProvisioningRecord) error {
	db := GetQueryer(ctx, r.pool)
	now := time.Now().UTC()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = now
	}

	query := `
		INSERT INTO ordering.provisioning_records (
			provisioning_id, order_id, tenant_id, brand_id, customer_id,
			account_id, subscriber_id, product_id, network_identity,
			service_type, status, failure_reason, provider_ref,
			jurisdiction_code, correlation_id, trace_id, evidence_id,
			created_at, updated_at
		) VALUES (
			COALESCE(NULLIF($1,'')::uuid, gen_random_uuid()), $2::uuid, $3::uuid, $4::uuid, $5::uuid,
			$6::uuid, NULLIF($7,'')::uuid, $8::uuid, $9,
			$10, $11, $12, $13,
			$14, $15, $16, $17,
			$18, $19
		) RETURNING provisioning_id, created_at, updated_at
	`
	return db.QueryRow(ctx, query,
		p.ProvisioningID, p.OrderID, p.TenantID, p.BrandID, p.CustomerID,
		p.AccountID, p.SubscriberID, p.ProductID, p.NetworkIdentity,
		p.ServiceType, p.Status, p.FailureReason, p.ProviderRef,
		p.JurisdictionCode, p.CorrelationID, p.TraceID, p.EvidenceID,
		p.CreatedAt, p.UpdatedAt,
	).Scan(&p.ProvisioningID, &p.CreatedAt, &p.UpdatedAt)
}

func (r *provisioningRepository) GetByID(ctx context.Context, tenantID, provisioningID string) (*provisioning.ProvisioningRecord, error) {
	db := GetQueryer(ctx, r.pool)
	return r.scan(db.QueryRow(ctx, `
		SELECT provisioning_id, order_id, tenant_id, brand_id, customer_id,
		       account_id, COALESCE(subscriber_id::text,''), product_id, network_identity,
		       service_type, status, failure_reason, provider_ref,
		       jurisdiction_code, correlation_id, trace_id, evidence_id,
		       created_at, updated_at
		FROM ordering.provisioning_records
		WHERE provisioning_id=$1::uuid AND tenant_id=$2::uuid
	`, provisioningID, tenantID))
}

func (r *provisioningRepository) GetByOrderID(ctx context.Context, tenantID, orderID string) (*provisioning.ProvisioningRecord, error) {
	db := GetQueryer(ctx, r.pool)
	return r.scan(db.QueryRow(ctx, `
		SELECT provisioning_id, order_id, tenant_id, brand_id, customer_id,
		       account_id, COALESCE(subscriber_id::text,''), product_id, network_identity,
		       service_type, status, failure_reason, provider_ref,
		       jurisdiction_code, correlation_id, trace_id, evidence_id,
		       created_at, updated_at
		FROM ordering.provisioning_records
		WHERE order_id=$1::uuid AND tenant_id=$2::uuid
	`, orderID, tenantID))
}

func (r *provisioningRepository) scan(row pgx.Row) (*provisioning.ProvisioningRecord, error) {
	var p provisioning.ProvisioningRecord
	err := row.Scan(
		&p.ProvisioningID, &p.OrderID, &p.TenantID, &p.BrandID, &p.CustomerID,
		&p.AccountID, &p.SubscriberID, &p.ProductID, &p.NetworkIdentity,
		&p.ServiceType, &p.Status, &p.FailureReason, &p.ProviderRef,
		&p.JurisdictionCode, &p.CorrelationID, &p.TraceID, &p.EvidenceID,
		&p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("provisioning get: %w", err)
	}
	return &p, nil
}

func (r *provisioningRepository) Update(ctx context.Context, p *provisioning.ProvisioningRecord) error {
	db := GetQueryer(ctx, r.pool)
	p.UpdatedAt = time.Now().UTC()
	query := `
		UPDATE ordering.provisioning_records
		SET status=$1, failure_reason=$2, provider_ref=$3, network_identity=$4, updated_at=$5
		WHERE provisioning_id=$6::uuid AND tenant_id=$7::uuid
	`
	cmd, err := db.Exec(ctx, query,
		p.Status, p.FailureReason, p.ProviderRef, p.NetworkIdentity, p.UpdatedAt,
		p.ProvisioningID, p.TenantID,
	)
	if err != nil {
		return fmt.Errorf("provisioning update: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return errors.New("provisioning record not found or tenant mismatch")
	}
	return nil
}

func (r *provisioningRepository) ListByCustomer(ctx context.Context, tenantID, customerID string, limit, offset int) ([]*provisioning.ProvisioningRecord, error) {
	db := GetQueryer(ctx, r.pool)
	query := `
		SELECT provisioning_id, order_id, tenant_id, brand_id, customer_id,
		       account_id, COALESCE(subscriber_id::text,''), product_id, network_identity,
		       service_type, status, failure_reason, provider_ref,
		       jurisdiction_code, correlation_id, trace_id, evidence_id,
		       created_at, updated_at
		FROM ordering.provisioning_records
		WHERE tenant_id=$1::uuid AND customer_id=$2::uuid
		ORDER BY created_at DESC LIMIT $3 OFFSET $4
	`
	rows, err := db.Query(ctx, query, tenantID, customerID, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("provisioning list: %w", err)
	}
	defer rows.Close()

	var records []*provisioning.ProvisioningRecord
	for rows.Next() {
		var p provisioning.ProvisioningRecord
		if err := rows.Scan(
			&p.ProvisioningID, &p.OrderID, &p.TenantID, &p.BrandID, &p.CustomerID,
			&p.AccountID, &p.SubscriberID, &p.ProductID, &p.NetworkIdentity,
			&p.ServiceType, &p.Status, &p.FailureReason, &p.ProviderRef,
			&p.JurisdictionCode, &p.CorrelationID, &p.TraceID, &p.EvidenceID,
			&p.CreatedAt, &p.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("provisioning list scan: %w", err)
		}
		records = append(records, &p)
	}
	return records, rows.Err()
}
