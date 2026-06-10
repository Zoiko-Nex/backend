package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/order-management-provisioning/internal/domain/orderitem"
)

type orderItemRepository struct {
	pool *pgxpool.Pool
}

func NewOrderItemRepository(pool *pgxpool.Pool) orderitem.OrderItemRepository {
	return &orderItemRepository{pool: pool}
}

func (r *orderItemRepository) Create(ctx context.Context, i *orderitem.OrderItem) error {
	db := GetQueryer(ctx, r.pool)
	now := time.Now().UTC()
	if i.CreatedAt.IsZero() {
		i.CreatedAt = now
	}
	if i.UpdatedAt.IsZero() {
		i.UpdatedAt = now
	}

	query := `
		INSERT INTO ordering.order_items (
			order_item_id, order_id, product_id, offer_id,
			catalog_version_id, quantity, amount_minor_units, currency_code,
			status, trace_id, correlation_id, created_at, updated_at
		) VALUES (
			COALESCE(NULLIF($1,'')::uuid, gen_random_uuid()), $2::uuid, $3::uuid,
			NULLIF($4,'')::uuid,
			$5, $6, $7, $8,
			$9, $10, $11, $12, $13
		) RETURNING order_item_id, created_at, updated_at
	`
	return db.QueryRow(ctx, query,
		i.OrderItemID, i.OrderID, i.ProductID,
		i.OfferID,
		i.CatalogVersionID, i.Quantity, i.AmountMinorUnits, i.CurrencyCode,
		i.Status, i.TraceID, i.CorrelationID, i.CreatedAt, i.UpdatedAt,
	).Scan(&i.OrderItemID, &i.CreatedAt, &i.UpdatedAt)
}

func (r *orderItemRepository) GetByID(ctx context.Context, orderItemID string) (*orderitem.OrderItem, error) {
	db := GetQueryer(ctx, r.pool)
	query := `
		SELECT order_item_id, order_id, product_id, COALESCE(offer_id::text,''),
		       catalog_version_id, quantity, amount_minor_units, currency_code,
		       status, trace_id, correlation_id, created_at, updated_at
		FROM ordering.order_items
		WHERE order_item_id=$1::uuid
	`
	var i orderitem.OrderItem
	err := db.QueryRow(ctx, query, orderItemID).Scan(
		&i.OrderItemID, &i.OrderID, &i.ProductID, &i.OfferID,
		&i.CatalogVersionID, &i.Quantity, &i.AmountMinorUnits, &i.CurrencyCode,
		&i.Status, &i.TraceID, &i.CorrelationID, &i.CreatedAt, &i.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("order_item get: %w", err)
	}
	return &i, nil
}

func (r *orderItemRepository) ListByOrder(ctx context.Context, orderID string) ([]*orderitem.OrderItem, error) {
	db := GetQueryer(ctx, r.pool)
	query := `
		SELECT order_item_id, order_id, product_id, COALESCE(offer_id::text,''),
		       catalog_version_id, quantity, amount_minor_units, currency_code,
		       status, trace_id, correlation_id, created_at, updated_at
		FROM ordering.order_items
		WHERE order_id=$1::uuid
		ORDER BY created_at ASC
	`
	rows, err := db.Query(ctx, query, orderID)
	if err != nil {
		return nil, fmt.Errorf("order_item list: %w", err)
	}
	defer rows.Close()

	var items []*orderitem.OrderItem
	for rows.Next() {
		var i orderitem.OrderItem
		if err := rows.Scan(
			&i.OrderItemID, &i.OrderID, &i.ProductID, &i.OfferID,
			&i.CatalogVersionID, &i.Quantity, &i.AmountMinorUnits, &i.CurrencyCode,
			&i.Status, &i.TraceID, &i.CorrelationID, &i.CreatedAt, &i.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("order_item list scan: %w", err)
		}
		items = append(items, &i)
	}
	return items, rows.Err()
}
