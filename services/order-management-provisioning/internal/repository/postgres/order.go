package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/order-management-provisioning/internal/domain/order"
)

type orderRepository struct {
	pool *pgxpool.Pool
}

func NewOrderRepository(pool *pgxpool.Pool) order.OrderRepository {
	return &orderRepository{pool: pool}
}

// orderColumns is the single SELECT list for an order, so every read loads the
// same fields, including the optimistic-lock version and the actor columns.
const orderColumns = `
		order_id, tenant_id, brand_id, customer_id, account_id,
		COALESCE(subscriber_id::text,''), order_type, status,
		catalog_version_id, policy_version_id,
		jurisdiction_code, country_code, currency_code,
		failure_reason, correlation_id, trace_id, evidence_id,
		created_at, updated_at,
		version, data_residency_region, causation_id, workflow_id,
		COALESCE(created_by,''), COALESCE(updated_by,'')`

func scanOrder(row pgx.Row) (*order.Order, error) {
	var o order.Order
	err := row.Scan(
		&o.OrderID, &o.TenantID, &o.BrandID, &o.CustomerID, &o.AccountID,
		&o.SubscriberID, &o.OrderType, &o.Status,
		&o.CatalogVersionID, &o.PolicyVersionID,
		&o.JurisdictionCode, &o.CountryCode, &o.CurrencyCode,
		&o.FailureReason, &o.CorrelationID, &o.TraceID, &o.EvidenceID,
		&o.CreatedAt, &o.UpdatedAt,
		&o.Version, &o.DataResidencyRegion, &o.CausationID, &o.WorkflowID,
		&o.CreatedBy, &o.UpdatedBy,
	)
	if err != nil {
		return nil, err
	}
	return &o, nil
}

func (r *orderRepository) Create(ctx context.Context, o *order.Order) error {
	db := GetQueryer(ctx, r.pool)
	now := time.Now().UTC()
	if o.CreatedAt.IsZero() {
		o.CreatedAt = now
	}
	if o.UpdatedAt.IsZero() {
		o.UpdatedAt = now
	}
	if o.Version == 0 {
		o.Version = 1
	}

	query := `
		INSERT INTO ordering.orders (
			order_id, tenant_id, brand_id, customer_id, account_id, subscriber_id,
			order_type, status, catalog_version_id, policy_version_id,
			jurisdiction_code, country_code, currency_code,
			failure_reason, correlation_id, trace_id, evidence_id,
			created_at, updated_at, version, created_by, updated_by
		) VALUES (
			COALESCE(NULLIF($1,'')::uuid, gen_random_uuid()), $2::uuid, $3::uuid,
			$4::uuid, $5::uuid, NULLIF($6,'')::uuid,
			$7, $8, $9, $10,
			$11, $12, $13,
			$14, $15, $16, $17,
			$18, $19, $20, NULLIF($21,''), NULLIF($22,'')
		) RETURNING order_id, created_at, updated_at
	`
	return db.QueryRow(ctx, query,
		o.OrderID, o.TenantID, o.BrandID,
		o.CustomerID, o.AccountID, o.SubscriberID,
		o.OrderType, o.Status, o.CatalogVersionID, o.PolicyVersionID,
		o.JurisdictionCode, o.CountryCode, o.CurrencyCode,
		o.FailureReason, o.CorrelationID, o.TraceID, o.EvidenceID,
		o.CreatedAt, o.UpdatedAt, o.Version, o.CreatedBy, o.UpdatedBy,
	).Scan(&o.OrderID, &o.CreatedAt, &o.UpdatedAt)
}

func (r *orderRepository) GetByID(ctx context.Context, tenantID, orderID string) (*order.Order, error) {
	return r.get(ctx, tenantID, orderID, "")
}

// GetByIDForUpdate is GetByID with a row lock held until the surrounding
// transaction ends. It must be called inside TxManager.WithinTransaction.
func (r *orderRepository) GetByIDForUpdate(ctx context.Context, tenantID, orderID string) (*order.Order, error) {
	if _, ok := txFromContext(ctx); !ok {
		return nil, errors.New("order GetByIDForUpdate requires a transaction")
	}
	return r.get(ctx, tenantID, orderID, " FOR UPDATE")
}

func (r *orderRepository) get(ctx context.Context, tenantID, orderID, lock string) (*order.Order, error) {
	db := GetQueryer(ctx, r.pool)
	o, err := scanOrder(db.QueryRow(ctx, `
		SELECT `+orderColumns+`
		FROM ordering.orders
		WHERE order_id=$1::uuid AND tenant_id=$2::uuid`+lock, orderID, tenantID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("order get: %w", err)
	}
	return o, nil
}

// Update persists exactly one state transition of o.
//
// Optimistic lock (ZN-ADR-004): the domain transition increments o.Version, so
// the row is written only while the stored version is still o.Version-1, i.e.
// nobody else has written the order since it was loaded. Two concurrent
// transitions from the same state cannot both succeed; the loser gets
// order.ErrVersionConflict and writes nothing. evidence_id is only overwritten
// by a non-empty value, so a transition that carries no evidence keeps any
// reference already recorded.
func (r *orderRepository) Update(ctx context.Context, o *order.Order) error {
	db := GetQueryer(ctx, r.pool)
	o.UpdatedAt = time.Now().UTC()
	cmd, err := db.Exec(ctx, `
		UPDATE ordering.orders
		SET status=$1, failure_reason=$2, updated_at=$3, updated_by=NULLIF($4,''),
		    causation_id=$5, evidence_id=COALESCE(NULLIF($6,''), evidence_id),
		    version=$7
		WHERE order_id=$8::uuid AND tenant_id=$9::uuid AND version=$10
	`,
		o.Status, o.FailureReason, o.UpdatedAt, o.UpdatedBy,
		o.CausationID, o.EvidenceID,
		o.Version,
		o.OrderID, o.TenantID, o.Version-1,
	)
	if err != nil {
		return fmt.Errorf("order update: %w", err)
	}
	if cmd.RowsAffected() == 1 {
		return nil
	}
	var exists bool
	if err := db.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM ordering.orders WHERE order_id=$1::uuid AND tenant_id=$2::uuid)`,
		o.OrderID, o.TenantID).Scan(&exists); err != nil {
		return fmt.Errorf("order update: %w", err)
	}
	if exists {
		return order.ErrVersionConflict
	}
	return errors.New("order not found or tenant mismatch")
}

func (r *orderRepository) ListByAccount(ctx context.Context, tenantID, accountID string, limit, offset int) ([]*order.Order, error) {
	return r.list(ctx, tenantID, "account_id", accountID, limit, offset)
}

func (r *orderRepository) ListByCustomer(ctx context.Context, tenantID, customerID string, limit, offset int) ([]*order.Order, error) {
	return r.list(ctx, tenantID, "customer_id", customerID, limit, offset)
}

func (r *orderRepository) ListByTenant(ctx context.Context, tenantID, brandID string, limit, offset int) ([]*order.Order, error) {
	db := GetQueryer(ctx, r.pool)

	// brandID is an optional filter -- e.g. a multi-brand tenant like
	// "VI Group" viewing only "Vodafone"'s orders vs "Idea"'s. Empty means
	// every brand under the tenant, preserving the existing behavior.
	var rows pgx.Rows
	var err error
	if brandID == "" {
		rows, err = db.Query(ctx, `
			SELECT `+orderColumns+`
			FROM ordering.orders
			WHERE tenant_id=$1::uuid
			ORDER BY created_at DESC LIMIT $2 OFFSET $3
		`, tenantID, limit, offset)
	} else {
		rows, err = db.Query(ctx, `
			SELECT `+orderColumns+`
			FROM ordering.orders
			WHERE tenant_id=$1::uuid AND brand_id=$2::uuid
			ORDER BY created_at DESC LIMIT $3 OFFSET $4
		`, tenantID, brandID, limit, offset)
	}
	if err != nil {
		return nil, fmt.Errorf("order list by tenant: %w", err)
	}
	defer rows.Close()

	var orders []*order.Order
	for rows.Next() {
		o, err := scanOrder(rows)
		if err != nil {
			return nil, fmt.Errorf("order list by tenant scan: %w", err)
		}
		orders = append(orders, o)
	}
	return orders, rows.Err()
}

func (r *orderRepository) list(ctx context.Context, tenantID, filterCol, filterVal string, limit, offset int) ([]*order.Order, error) {
	db := GetQueryer(ctx, r.pool)
	query := fmt.Sprintf(`
		SELECT `+orderColumns+`
		FROM ordering.orders
		WHERE tenant_id=$1::uuid AND %s=$2::uuid
		ORDER BY created_at DESC LIMIT $3 OFFSET $4
	`, filterCol)

	rows, err := db.Query(ctx, query, tenantID, filterVal, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("order list: %w", err)
	}
	defer rows.Close()

	var orders []*order.Order
	for rows.Next() {
		o, err := scanOrder(rows)
		if err != nil {
			return nil, fmt.Errorf("order list scan: %w", err)
		}
		orders = append(orders, o)
	}
	return orders, rows.Err()
}
