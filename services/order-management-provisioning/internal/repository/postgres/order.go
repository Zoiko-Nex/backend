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

func (r *orderRepository) Create(ctx context.Context, o *order.Order) error {
	db := GetQueryer(ctx, r.pool)
	now := time.Now().UTC()
	if o.CreatedAt.IsZero() {
		o.CreatedAt = now
	}
	if o.UpdatedAt.IsZero() {
		o.UpdatedAt = now
	}

	query := `
		INSERT INTO ordering.orders (
			order_id, tenant_id, brand_id, customer_id, account_id, subscriber_id,
			order_type, status, catalog_version_id, policy_version_id,
			jurisdiction_code, country_code, currency_code,
			failure_reason, correlation_id, trace_id, evidence_id,
			created_at, updated_at
		) VALUES (
			COALESCE(NULLIF($1,'')::uuid, gen_random_uuid()), $2::uuid, $3::uuid,
			$4::uuid, $5::uuid, NULLIF($6,'')::uuid,
			$7, $8, $9, $10,
			$11, $12, $13,
			$14, $15, $16, $17,
			$18, $19
		) RETURNING order_id, created_at, updated_at
	`
	return db.QueryRow(ctx, query,
		o.OrderID, o.TenantID, o.BrandID,
		o.CustomerID, o.AccountID, o.SubscriberID,
		o.OrderType, o.Status, o.CatalogVersionID, o.PolicyVersionID,
		o.JurisdictionCode, o.CountryCode, o.CurrencyCode,
		o.FailureReason, o.CorrelationID, o.TraceID, o.EvidenceID,
		o.CreatedAt, o.UpdatedAt,
	).Scan(&o.OrderID, &o.CreatedAt, &o.UpdatedAt)
}

func (r *orderRepository) GetByID(ctx context.Context, tenantID, orderID string) (*order.Order, error) {
	db := GetQueryer(ctx, r.pool)
	query := `
		SELECT order_id, tenant_id, brand_id, customer_id, account_id,
		       COALESCE(subscriber_id::text,''), order_type, status,
		       catalog_version_id, policy_version_id,
		       jurisdiction_code, country_code, currency_code,
		       failure_reason, correlation_id, trace_id, evidence_id,
		       created_at, updated_at
		FROM ordering.orders
		WHERE order_id=$1::uuid AND tenant_id=$2::uuid
	`
	var o order.Order
	err := db.QueryRow(ctx, query, orderID, tenantID).Scan(
		&o.OrderID, &o.TenantID, &o.BrandID, &o.CustomerID, &o.AccountID,
		&o.SubscriberID, &o.OrderType, &o.Status,
		&o.CatalogVersionID, &o.PolicyVersionID,
		&o.JurisdictionCode, &o.CountryCode, &o.CurrencyCode,
		&o.FailureReason, &o.CorrelationID, &o.TraceID, &o.EvidenceID,
		&o.CreatedAt, &o.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("order get: %w", err)
	}
	return &o, nil
}

func (r *orderRepository) Update(ctx context.Context, o *order.Order) error {
	db := GetQueryer(ctx, r.pool)
	o.UpdatedAt = time.Now().UTC()
	query := `
		UPDATE ordering.orders
		SET status=$1, failure_reason=$2, updated_at=$3
		WHERE order_id=$4::uuid AND tenant_id=$5::uuid
	`
	cmd, err := db.Exec(ctx, query,
		o.Status, o.FailureReason, o.UpdatedAt,
		o.OrderID, o.TenantID,
	)
	if err != nil {
		return fmt.Errorf("order update: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return errors.New("order not found or tenant mismatch")
	}
	return nil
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
			SELECT order_id, tenant_id, brand_id, customer_id, account_id,
			       COALESCE(subscriber_id::text,''), order_type, status,
			       catalog_version_id, policy_version_id,
			       jurisdiction_code, country_code, currency_code,
			       failure_reason, correlation_id, trace_id, evidence_id,
			       created_at, updated_at
			FROM ordering.orders
			WHERE tenant_id=$1::uuid
			ORDER BY created_at DESC LIMIT $2 OFFSET $3
		`, tenantID, limit, offset)
	} else {
		rows, err = db.Query(ctx, `
			SELECT order_id, tenant_id, brand_id, customer_id, account_id,
			       COALESCE(subscriber_id::text,''), order_type, status,
			       catalog_version_id, policy_version_id,
			       jurisdiction_code, country_code, currency_code,
			       failure_reason, correlation_id, trace_id, evidence_id,
			       created_at, updated_at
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
		var o order.Order
		if err := rows.Scan(
			&o.OrderID, &o.TenantID, &o.BrandID, &o.CustomerID, &o.AccountID,
			&o.SubscriberID, &o.OrderType, &o.Status,
			&o.CatalogVersionID, &o.PolicyVersionID,
			&o.JurisdictionCode, &o.CountryCode, &o.CurrencyCode,
			&o.FailureReason, &o.CorrelationID, &o.TraceID, &o.EvidenceID,
			&o.CreatedAt, &o.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("order list by tenant scan: %w", err)
		}
		orders = append(orders, &o)
	}
	return orders, rows.Err()
}

func (r *orderRepository) list(ctx context.Context, tenantID, filterCol, filterVal string, limit, offset int) ([]*order.Order, error) {
	db := GetQueryer(ctx, r.pool)
	query := fmt.Sprintf(`
		SELECT order_id, tenant_id, brand_id, customer_id, account_id,
		       COALESCE(subscriber_id::text,''), order_type, status,
		       catalog_version_id, policy_version_id,
		       jurisdiction_code, country_code, currency_code,
		       failure_reason, correlation_id, trace_id, evidence_id,
		       created_at, updated_at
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
		var o order.Order
		if err := rows.Scan(
			&o.OrderID, &o.TenantID, &o.BrandID, &o.CustomerID, &o.AccountID,
			&o.SubscriberID, &o.OrderType, &o.Status,
			&o.CatalogVersionID, &o.PolicyVersionID,
			&o.JurisdictionCode, &o.CountryCode, &o.CurrencyCode,
			&o.FailureReason, &o.CorrelationID, &o.TraceID, &o.EvidenceID,
			&o.CreatedAt, &o.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("order list scan: %w", err)
		}
		orders = append(orders, &o)
	}
	return orders, rows.Err()
}
