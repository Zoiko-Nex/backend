package orderitem

import (
	"errors"
	"time"
)

var (
	ErrMissingOrderID        = errors.New("order ID is required")
	ErrMissingProductID      = errors.New("product ID is required")
	ErrInvalidQuantity       = errors.New("quantity must be at least 1")
	ErrMissingCatalogVersion = errors.New("catalog_version_id is required: billing and rating must be able to reference the catalog version active at order time")
	// ErrMissingTenantID is returned by repositories when asked to read or write an
	// item without a tenant. Every item query is tenant-scoped (P0-1).
	ErrMissingTenantID = errors.New("tenant ID is required")
)

// OrderItem is a line on an Order referencing a versioned Product/Offer.
// The catalog_version_id is mandatory — billing and rating must reference
// the version active at order time (Billing Ecosystem Guide §8.1).
type OrderItem struct {
	OrderItemID string
	OrderID     string
	// TenantID is the owning tenant. It always equals the parent order's tenant:
	// the usecase copies it from the tenant-verified order, and the database
	// enforces it with a composite foreign key (migration 000004).
	TenantID         string
	ProductID        string
	OfferID          string
	CatalogVersionID string
	Quantity         int
	// AmountMinorUnits is the agreed price at order time — exact minor units per ADR-005.
	AmountMinorUnits int64
	CurrencyCode     string
	Status           string
	TraceID          string
	CorrelationID    string
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// EventOrderItemCreated is the canonical name of the event written when an
// item is added to an order. (It was "OrderItemCreated", which the outbox
// published as ordering.unknown.OrderItemCreated.v1.)
const EventOrderItemCreated = "ordering.order_item.created.v1"

type OrderItemEvent struct {
	OrderItemID string    `json:"order_item_id"`
	OrderID     string    `json:"order_id"`
	ProductID   string    `json:"product_id"`
	EventType   string    `json:"event_type"`
	Timestamp   time.Time `json:"timestamp"`
}

func (i *OrderItem) Validate() error {
	if i.OrderID == "" {
		return ErrMissingOrderID
	}
	if i.ProductID == "" {
		return ErrMissingProductID
	}
	if i.Quantity < 1 {
		return ErrInvalidQuantity
	}
	// The struct comment above has always declared this mandatory and the column is
	// NOT NULL, but nothing enforced it and an empty string satisfies the constraint.
	// A line with no catalog version cannot be re-rated or defended later.
	if i.CatalogVersionID == "" {
		return ErrMissingCatalogVersion
	}
	return nil
}

func (i *OrderItem) Create(
	id, orderID, productID, offerID, catalogVersionID,
	currencyCode, correlationID, traceID string,
	quantity int,
	amountMinorUnits int64,
) (*OrderItemEvent, error) {
	i.OrderItemID = id
	i.OrderID = orderID
	i.ProductID = productID
	i.OfferID = offerID
	i.CatalogVersionID = catalogVersionID
	i.Quantity = quantity
	i.AmountMinorUnits = amountMinorUnits
	i.CurrencyCode = currencyCode
	i.Status = "PENDING"
	i.CorrelationID = correlationID
	i.TraceID = traceID
	i.CreatedAt = time.Now().UTC()
	i.UpdatedAt = time.Now().UTC()

	if err := i.Validate(); err != nil {
		return nil, err
	}
	return &OrderItemEvent{
		OrderItemID: i.OrderItemID, OrderID: i.OrderID,
		ProductID: i.ProductID, EventType: EventOrderItemCreated, Timestamp: i.CreatedAt,
	}, nil
}
