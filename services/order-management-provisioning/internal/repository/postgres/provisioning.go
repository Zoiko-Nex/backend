package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/order-management-provisioning/internal/domain/provisioning"
)

type provisioningRepository struct {
	pool *pgxpool.Pool
}

func NewProvisioningRepository(pool *pgxpool.Pool) provisioning.ProvisioningRepository {
	return &provisioningRepository{pool: pool}
}

// provisioningColumns is the single SELECT list for a provisioning record.
const provisioningColumns = `
		provisioning_id, order_id, tenant_id, brand_id, customer_id,
		account_id, COALESCE(subscriber_id::text,''), product_id, network_identity,
		service_type, status, failure_reason, provider_ref,
		jurisdiction_code, correlation_id, trace_id, evidence_id,
		created_at, updated_at,
		version, data_residency_region, causation_id,
		COALESCE(created_by,''), COALESCE(updated_by,''),
		fulfilment_route, supplier_code, COALESCE(routing_policy_id::text,'')`

func (r *provisioningRepository) Create(ctx context.Context, p *provisioning.ProvisioningRecord) error {
	db := GetQueryer(ctx, r.pool)
	now := time.Now().UTC()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = now
	}
	if p.Version == 0 {
		p.Version = 1
	}
	route := p.FulfilmentRoute
	if route == "" {
		route = provisioning.RouteAPI
	}

	query := `
		INSERT INTO ordering.provisioning_records (
			provisioning_id, order_id, tenant_id, brand_id, customer_id,
			account_id, subscriber_id, product_id, network_identity,
			service_type, status, failure_reason, provider_ref,
			jurisdiction_code, correlation_id, trace_id, evidence_id,
			created_at, updated_at, version, created_by, updated_by,
			fulfilment_route, supplier_code, routing_policy_id
		) VALUES (
			COALESCE(NULLIF($1,'')::uuid, gen_random_uuid()), $2::uuid, $3::uuid, $4::uuid, $5::uuid,
			$6::uuid, NULLIF($7,'')::uuid, $8::uuid, $9,
			$10, $11, $12, $13,
			$14, $15, $16, $17,
			$18, $19, $20, NULLIF($21,''), NULLIF($22,''),
			$23, $24, NULLIF($25,'')::uuid
		) RETURNING provisioning_id, created_at, updated_at
	`
	err := db.QueryRow(ctx, query,
		p.ProvisioningID, p.OrderID, p.TenantID, p.BrandID, p.CustomerID,
		p.AccountID, p.SubscriberID, p.ProductID, p.NetworkIdentity,
		p.ServiceType, p.Status, p.FailureReason, p.ProviderRef,
		p.JurisdictionCode, p.CorrelationID, p.TraceID, p.EvidenceID,
		p.CreatedAt, p.UpdatedAt, p.Version, p.CreatedBy, p.UpdatedBy,
		route, p.SupplierCode, p.RoutingPolicyID,
	).Scan(&p.ProvisioningID, &p.CreatedAt, &p.UpdatedAt)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "uq_provisioning_routed_order_product" {
		return provisioning.ErrDuplicateProvisioning
	}
	return err
}

func (r *provisioningRepository) GetByID(ctx context.Context, tenantID, provisioningID string) (*provisioning.ProvisioningRecord, error) {
	db := GetQueryer(ctx, r.pool)
	return r.scan(db.QueryRow(ctx, `
		SELECT `+provisioningColumns+`
		FROM ordering.provisioning_records
		WHERE provisioning_id=$1::uuid AND tenant_id=$2::uuid
	`, provisioningID, tenantID))
}

// GetByIDForUpdate is GetByID with a row lock held until the surrounding
// transaction ends. It must be called inside TxManager.WithinTransaction.
func (r *provisioningRepository) GetByIDForUpdate(ctx context.Context, tenantID, provisioningID string) (*provisioning.ProvisioningRecord, error) {
	tx, ok := txFromContext(ctx)
	if !ok {
		return nil, errors.New("provisioning GetByIDForUpdate requires a transaction")
	}
	return r.scan(tx.QueryRow(ctx, `
		SELECT `+provisioningColumns+`
		FROM ordering.provisioning_records
		WHERE provisioning_id=$1::uuid AND tenant_id=$2::uuid
		FOR UPDATE
	`, provisioningID, tenantID))
}

// GetByOrderID returns the order's provisioning record. An order may carry more
// than one record (nothing in the schema prevents it), so the result is made
// deterministic: the most recently created record wins.
func (r *provisioningRepository) GetByOrderID(ctx context.Context, tenantID, orderID string) (*provisioning.ProvisioningRecord, error) {
	db := GetQueryer(ctx, r.pool)
	return r.scan(db.QueryRow(ctx, `
		SELECT `+provisioningColumns+`
		FROM ordering.provisioning_records
		WHERE order_id=$1::uuid AND tenant_id=$2::uuid
		ORDER BY created_at DESC, provisioning_id DESC
		LIMIT 1
	`, orderID, tenantID))
}

func scanProvisioning(row pgx.Row) (*provisioning.ProvisioningRecord, error) {
	var p provisioning.ProvisioningRecord
	err := row.Scan(
		&p.ProvisioningID, &p.OrderID, &p.TenantID, &p.BrandID, &p.CustomerID,
		&p.AccountID, &p.SubscriberID, &p.ProductID, &p.NetworkIdentity,
		&p.ServiceType, &p.Status, &p.FailureReason, &p.ProviderRef,
		&p.JurisdictionCode, &p.CorrelationID, &p.TraceID, &p.EvidenceID,
		&p.CreatedAt, &p.UpdatedAt,
		&p.Version, &p.DataResidencyRegion, &p.CausationID,
		&p.CreatedBy, &p.UpdatedBy,
		&p.FulfilmentRoute, &p.SupplierCode, &p.RoutingPolicyID,
	)
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (r *provisioningRepository) scan(row pgx.Row) (*provisioning.ProvisioningRecord, error) {
	p, err := scanProvisioning(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("provisioning get: %w", err)
	}
	return p, nil
}

// Update persists exactly one state transition of p, under the same optimistic
// lock as orderRepository.Update: the row is written only while its stored
// version is p.Version-1, otherwise provisioning.ErrVersionConflict.
//
// fulfilment_route, supplier_code and routing_policy_id are deliberately
// absent: they are fixed when the record is created, and the database refuses
// to change them (trg_provisioning_route_immutable, migration 000005, and
// trg_provisioning_policy_immutable, migration 000006).
func (r *provisioningRepository) Update(ctx context.Context, p *provisioning.ProvisioningRecord) error {
	db := GetQueryer(ctx, r.pool)
	p.UpdatedAt = time.Now().UTC()
	cmd, err := db.Exec(ctx, `
		UPDATE ordering.provisioning_records
		SET status=$1, failure_reason=$2, provider_ref=$3, network_identity=$4, updated_at=$5,
		    updated_by=NULLIF($6,''), causation_id=$7,
		    evidence_id=COALESCE(NULLIF($8,''), evidence_id), version=$9
		WHERE provisioning_id=$10::uuid AND tenant_id=$11::uuid AND version=$12
	`,
		p.Status, p.FailureReason, p.ProviderRef, p.NetworkIdentity, p.UpdatedAt,
		p.UpdatedBy, p.CausationID, p.EvidenceID, p.Version,
		p.ProvisioningID, p.TenantID, p.Version-1,
	)
	if err != nil {
		return fmt.Errorf("provisioning update: %w", err)
	}
	if cmd.RowsAffected() == 1 {
		return nil
	}
	var exists bool
	if err := db.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM ordering.provisioning_records WHERE provisioning_id=$1::uuid AND tenant_id=$2::uuid)`,
		p.ProvisioningID, p.TenantID).Scan(&exists); err != nil {
		return fmt.Errorf("provisioning update: %w", err)
	}
	if exists {
		return provisioning.ErrVersionConflict
	}
	return errors.New("provisioning record not found or tenant mismatch")
}

// NewProvisioningOrderLister returns the provisioning repository as an
// OrderRecordLister (issue #70 order activation check).
func NewProvisioningOrderLister(pool *pgxpool.Pool) provisioning.OrderRecordLister {
	return &provisioningRepository{pool: pool}
}

// ListByOrder returns every record of the order, oldest first.
func (r *provisioningRepository) ListByOrder(ctx context.Context, tenantID, orderID string) ([]*provisioning.ProvisioningRecord, error) {
	db := GetQueryer(ctx, r.pool)
	rows, err := db.Query(ctx, `
		SELECT `+provisioningColumns+`
		FROM ordering.provisioning_records
		WHERE tenant_id=$1::uuid AND order_id=$2::uuid
		ORDER BY created_at, provisioning_id
	`, tenantID, orderID)
	if err != nil {
		return nil, fmt.Errorf("provisioning list by order: %w", err)
	}
	defer rows.Close()
	var records []*provisioning.ProvisioningRecord
	for rows.Next() {
		p, err := scanProvisioning(rows)
		if err != nil {
			return nil, fmt.Errorf("provisioning list by order scan: %w", err)
		}
		records = append(records, p)
	}
	return records, rows.Err()
}

func (r *provisioningRepository) ListByCustomer(ctx context.Context, tenantID, customerID string, limit, offset int) ([]*provisioning.ProvisioningRecord, error) {
	db := GetQueryer(ctx, r.pool)
	rows, err := db.Query(ctx, `
		SELECT `+provisioningColumns+`
		FROM ordering.provisioning_records
		WHERE tenant_id=$1::uuid AND customer_id=$2::uuid
		ORDER BY created_at DESC LIMIT $3 OFFSET $4
	`, tenantID, customerID, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("provisioning list: %w", err)
	}
	defer rows.Close()

	var records []*provisioning.ProvisioningRecord
	for rows.Next() {
		p, err := scanProvisioning(rows)
		if err != nil {
			return nil, fmt.Errorf("provisioning list scan: %w", err)
		}
		records = append(records, p)
	}
	return records, rows.Err()
}
