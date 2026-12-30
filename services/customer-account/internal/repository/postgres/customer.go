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

// customerColumns is the canonical SELECT column list. Nullable text columns are
// COALESCEd to ” so they scan into plain Go strings.
const customerColumns = `
	customer_id, party_id, tenant_id, brand_id, customer_type, COALESCE(segment,''),
	risk_level, lifecycle_status, kyc_status,
	data_residency_region, COALESCE(jurisdiction_code,''), version, COALESCE(source_system,''),
	COALESCE(causation_id,''), COALESCE(created_by,''), COALESCE(updated_by,''), deleted_at, COALESCE(deleted_by,''),
	COALESCE(trace_id,''), COALESCE(correlation_id,''), COALESCE(evidence_id,''), created_at, updated_at,
	COALESCE(pii_erasure_key_id,''), erased_at, COALESCE(erased_by,''),
	COALESCE((SELECT p.masked_name FROM customer.parties p WHERE p.party_id = customers.party_id AND p.tenant_id = customers.tenant_id), '')`

func (r *customerRepository) Create(ctx context.Context, c *customer.Customer) error {
	db := GetQueryer(ctx, r.pool)
	now := time.Now().UTC()
	if c.CreatedAt.IsZero() {
		c.CreatedAt = now
	}
	if c.UpdatedAt.IsZero() {
		c.UpdatedAt = now
	}
	if c.Version == 0 {
		c.Version = 1
	}

	query := `
		INSERT INTO customer.customers
			(customer_id, party_id, tenant_id, brand_id, customer_type, segment,
			 risk_level, lifecycle_status, kyc_status,
			 data_residency_region, jurisdiction_code, version, source_system,
			 causation_id, created_by, updated_by,
			 trace_id, correlation_id, evidence_id, created_at, updated_at)
		VALUES
			(COALESCE(NULLIF($1,'')::uuid, gen_random_uuid()), $2::uuid, $3::uuid, $4::uuid,
			 $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21)
		RETURNING customer_id, created_at, updated_at
	`
	err := db.QueryRow(ctx, query,
		c.CustomerID, c.PartyID, c.TenantID, c.BrandID, c.CustomerType, nullStr(c.Segment),
		c.RiskLevel, c.LifecycleStatus, c.KYCStatus,
		c.DataResidencyRegion, nullStr(c.JurisdictionCode), c.Version, nullStr(c.SourceSystem),
		nullStr(c.CausationID), nullStr(c.CreatedBy), nullStr(c.UpdatedBy),
		nullStr(c.TraceID), nullStr(c.CorrelationID), nullStr(c.EvidenceID), c.CreatedAt, c.UpdatedAt,
	).Scan(&c.CustomerID, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return fmt.Errorf("customer create: %w", err)
	}
	return nil
}

func (r *customerRepository) GetByID(ctx context.Context, tenantID, customerID string) (*customer.Customer, error) {
	db := GetQueryer(ctx, r.pool)
	query := `SELECT ` + customerColumns + `
		FROM customer.customers
		WHERE customer_id=$1::uuid AND tenant_id=$2::uuid AND deleted_at IS NULL`
	c, err := scanCustomer(db.QueryRow(ctx, query, customerID, tenantID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("customer get: %w", err)
	}
	return c, nil
}

// Update persists a lifecycle/KYC change with optimistic locking (ZN-ADR-004).
// Domain mutators have already incremented c.Version, so the guard matches c.Version-1.
func (r *customerRepository) Update(ctx context.Context, c *customer.Customer) error {
	db := GetQueryer(ctx, r.pool)
	c.UpdatedAt = time.Now().UTC()
	query := `
		UPDATE customer.customers
		SET lifecycle_status=$1, kyc_status=$2, segment=$3, risk_level=$4,
		    version=$5, causation_id=$6, updated_by=$7, evidence_id=$8, updated_at=$9,
		    pii_erasure_key_id=$10, erased_at=$11, erased_by=$12
		WHERE customer_id=$13::uuid AND tenant_id=$14::uuid AND version=$15
	`
	cmd, err := db.Exec(ctx, query,
		c.LifecycleStatus, c.KYCStatus, nullStr(c.Segment), c.RiskLevel,
		c.Version, nullStr(c.CausationID), nullStr(c.UpdatedBy), nullStr(c.EvidenceID), c.UpdatedAt,
		nullStr(c.PIIErasureKeyID), c.ErasedAt, nullStr(c.ErasedBy),
		c.CustomerID, c.TenantID, c.Version-1,
	)
	if err != nil {
		return fmt.Errorf("customer update: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return customer.ErrVersionConflict
	}
	return nil
}

func (r *customerRepository) List(ctx context.Context, tenantID string) ([]customer.Customer, error) {
	db := GetQueryer(ctx, r.pool)
	query := `SELECT ` + customerColumns + `
		FROM customer.customers
		WHERE tenant_id=$1::uuid AND deleted_at IS NULL
		ORDER BY created_at DESC`

	rows, err := db.Query(ctx, query, tenantID)
	if err != nil {
		return nil, fmt.Errorf("customer list: %w", err)
	}
	defer rows.Close()

	var customers []customer.Customer
	for rows.Next() {
		c, err := scanCustomer(rows)
		if err != nil {
			return nil, fmt.Errorf("customer list scan: %w", err)
		}
		customers = append(customers, *c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("customer list iteration: %w", err)
	}
	return customers, nil
}

func scanCustomer(row pgx.Row) (*customer.Customer, error) {
	var c customer.Customer
	err := row.Scan(
		&c.CustomerID, &c.PartyID, &c.TenantID, &c.BrandID, &c.CustomerType, &c.Segment,
		&c.RiskLevel, &c.LifecycleStatus, &c.KYCStatus,
		&c.DataResidencyRegion, &c.JurisdictionCode, &c.Version, &c.SourceSystem,
		&c.CausationID, &c.CreatedBy, &c.UpdatedBy, &c.DeletedAt, &c.DeletedBy,
		&c.TraceID, &c.CorrelationID, &c.EvidenceID, &c.CreatedAt, &c.UpdatedAt,
		&c.PIIErasureKeyID, &c.ErasedAt, &c.ErasedBy, &c.MaskedName,
	)
	if err != nil {
		return nil, err
	}
	return &c, nil
}
