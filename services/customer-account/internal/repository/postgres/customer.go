package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/customer-account/internal/domain/customer"
)

type customerRepository struct {
	pool *pgxpool.Pool
}

func NewCustomerRepository(pool *pgxpool.Pool) customer.CustomerRepository {
	return &customerRepository{pool: pool}
}

func (r *customerRepository) Create(ctx context.Context, c *customer.Customer) error {
	db := GetQueryer(ctx, r.pool)
	now := time.Now().UTC()
	if c.CreatedAt.IsZero() {
		c.CreatedAt = now
	}
	if c.UpdatedAt.IsZero() {
		c.UpdatedAt = now
	}

	query := `
		INSERT INTO customer.customers
			(customer_id, party_id, tenant_id, brand_id, customer_type, segment,
			 risk_level, lifecycle_status, kyc_status, trace_id, correlation_id, evidence_id,
			 created_at, updated_at)
		VALUES
			(COALESCE(NULLIF($1,'')::uuid, gen_random_uuid()), $2::uuid, $3::uuid, $4::uuid,
			 $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
		RETURNING customer_id, created_at, updated_at
	`

	err := db.QueryRow(ctx, query,
		c.CustomerID, c.PartyID, c.TenantID, c.BrandID,
		c.CustomerType, c.Segment, c.RiskLevel, c.LifecycleStatus, c.KYCStatus,
		c.TraceID, c.CorrelationID, c.EvidenceID, c.CreatedAt, c.UpdatedAt,
	).Scan(&c.CustomerID, &c.CreatedAt, &c.UpdatedAt)

	if err != nil {
		return fmt.Errorf("customer create: %w", err)
	}
	return nil
}

func (r *customerRepository) GetByID(ctx context.Context, tenantID, customerID string) (*customer.Customer, error) {
	db := GetQueryer(ctx, r.pool)
	query := `
		SELECT customer_id, party_id, tenant_id, brand_id, customer_type, segment,
		       risk_level, lifecycle_status, kyc_status, trace_id, correlation_id, evidence_id,
		       created_at, updated_at
		FROM customer.customers
		WHERE customer_id=$1::uuid AND tenant_id=$2::uuid
	`
	var c customer.Customer
	err := db.QueryRow(ctx, query, customerID, tenantID).Scan(
		&c.CustomerID, &c.PartyID, &c.TenantID, &c.BrandID, &c.CustomerType, &c.Segment,
		&c.RiskLevel, &c.LifecycleStatus, &c.KYCStatus, &c.TraceID, &c.CorrelationID, &c.EvidenceID,
		&c.CreatedAt, &c.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("customer get: %w", err)
	}
	return &c, nil
}

func (r *customerRepository) Update(ctx context.Context, c *customer.Customer) error {
	db := GetQueryer(ctx, r.pool)
	c.UpdatedAt = time.Now().UTC()
	query := `
		UPDATE customer.customers
		SET lifecycle_status=$1, kyc_status=$2, segment=$3, risk_level=$4, updated_at=$5
		WHERE customer_id=$6::uuid AND tenant_id=$7::uuid
	`
	cmd, err := db.Exec(ctx, query,
		c.LifecycleStatus, c.KYCStatus, c.Segment, c.RiskLevel, c.UpdatedAt,
		c.CustomerID, c.TenantID,
	)
	if err != nil {
		return fmt.Errorf("customer update: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return errors.New("customer not found or tenant mismatch")
	}
	return nil
}
