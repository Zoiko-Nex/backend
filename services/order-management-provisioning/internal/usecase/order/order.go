package order

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"

	"zoikonex/order-management-provisioning/internal/domain/order"
	"zoikonex/order-management-provisioning/internal/domain/orderitem"
	"zoikonex/order-management-provisioning/internal/domain/outbox"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
)

// ucActor identifies the order usecase as the source/actor when no end-user
// subject is propagated. defaultResidencyRegion mirrors the migration default;
// ZN-ADR-007 requires production to resolve residency from tenant config.
const (
	ucActor                = "order-management-usecase"
	defaultResidencyRegion = "us-east-1"
)

// newWorkflowID mints the Temporal saga workflow id an order's lifecycle runs
// under (ZN-ADR saga). Deterministic format, random suffix.
func newWorkflowID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return fmt.Sprintf("order-saga-%x", b)
}

type OrderUsecase interface {
	CreateOrder(ctx context.Context,
		id, tenantID, brandID, customerID, accountID, subscriberID,
		orderType, catalogVersionID, policyVersionID, jurisdictionCode,
		countryCode, currencyCode, correlationID, traceID string,
	) (*order.Order, error)

	GetOrder(ctx context.Context, tenantID, orderID string) (*order.Order, error)

	ListOrdersByAccount(ctx context.Context, tenantID, accountID string, limit, offset int) ([]*order.Order, error)

	ListOrdersByCustomer(ctx context.Context, tenantID, customerID string, limit, offset int) ([]*order.Order, error)

	// ListOrdersByTenant returns every order for a tenant, most recent first.
	// Used by the platform-admin cross-tenant activity view, and by a
	// multi-brand tenant's own order screen when brandID narrows it to one
	// brand (empty brandID = every brand under the tenant).
	ListOrdersByTenant(ctx context.Context, tenantID, brandID string, limit, offset int) ([]*order.Order, error)

	AddOrderItem(ctx context.Context,
		itemID, orderID, productID, offerID, catalogVersionID,
		currencyCode, correlationID, traceID string,
		quantity int,
		amountMinorUnits int64,
	) (*orderitem.OrderItem, error)

	ListOrderItems(ctx context.Context, orderID string) ([]*orderitem.OrderItem, error)

	ValidateOrder(ctx context.Context, tenantID, orderID string) error

	ConfirmOrder(ctx context.Context, tenantID, orderID string) error

	StartProvisioning(ctx context.Context, tenantID, orderID string) error

	CompleteOrder(ctx context.Context, tenantID, orderID string) error

	ActivateOrder(ctx context.Context, tenantID, orderID string) error

	FailOrder(ctx context.Context, tenantID, orderID, reason string) error

	CancelOrder(ctx context.Context, tenantID, orderID, reason string) error
}

type orderUsecase struct {
	orderRepo  order.OrderRepository
	itemRepo   orderitem.OrderItemRepository
	outboxRepo outbox.OutboxRepository
	txManager  pgstore.TxManager
}

func NewOrderUsecase(
	orderRepo order.OrderRepository,
	itemRepo orderitem.OrderItemRepository,
	outboxRepo outbox.OutboxRepository,
	txManager pgstore.TxManager,
) OrderUsecase {
	return &orderUsecase{
		orderRepo:  orderRepo,
		itemRepo:   itemRepo,
		outboxRepo: outboxRepo,
		txManager:  txManager,
	}
}

func (u *orderUsecase) CreateOrder(ctx context.Context,
	id, tenantID, brandID, customerID, accountID, subscriberID,
	orderType, catalogVersionID, policyVersionID, jurisdictionCode,
	countryCode, currencyCode, correlationID, traceID string,
) (*order.Order, error) {
	var created *order.Order
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		o := &order.Order{}
		// The domain Create signature also takes data residency, the saga workflow
		// id, and audit/causation fields. Fill them here: residency defaults to the
		// migration default (production resolves it from tenant config), the
		// correlation id doubles as the initial causation id, and the actor is this
		// usecase when no end-user subject is propagated.
		event, err := o.Create(
			id, tenantID, brandID, customerID, accountID, subscriberID,
			orderType, catalogVersionID, policyVersionID, jurisdictionCode,
			countryCode, currencyCode, defaultResidencyRegion,
			newWorkflowID(), correlationID, correlationID, traceID, ucActor, ucActor,
		)
		if err != nil {
			return err
		}
		if err := u.orderRepo.Create(ctx, o); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		if err := u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "Order", AggregateID: o.OrderID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		}); err != nil {
			return err
		}
		created = o
		return nil
	})
	return created, err
}

func (u *orderUsecase) GetOrder(ctx context.Context, tenantID, orderID string) (*order.Order, error) {
	return u.orderRepo.GetByID(ctx, tenantID, orderID)
}

func (u *orderUsecase) ListOrdersByAccount(ctx context.Context, tenantID, accountID string, limit, offset int) ([]*order.Order, error) {
	return u.orderRepo.ListByAccount(ctx, tenantID, accountID, limit, offset)
}

func (u *orderUsecase) ListOrdersByCustomer(ctx context.Context, tenantID, customerID string, limit, offset int) ([]*order.Order, error) {
	return u.orderRepo.ListByCustomer(ctx, tenantID, customerID, limit, offset)
}

func (u *orderUsecase) ListOrdersByTenant(ctx context.Context, tenantID, brandID string, limit, offset int) ([]*order.Order, error) {
	return u.orderRepo.ListByTenant(ctx, tenantID, brandID, limit, offset)
}

func (u *orderUsecase) AddOrderItem(ctx context.Context,
	itemID, orderID, productID, offerID, catalogVersionID,
	currencyCode, correlationID, traceID string,
	quantity int,
	amountMinorUnits int64,
) (*orderitem.OrderItem, error) {
	var created *orderitem.OrderItem
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		i := &orderitem.OrderItem{}
		event, err := i.Create(
			itemID, orderID, productID, offerID, catalogVersionID,
			currencyCode, correlationID, traceID,
			quantity, amountMinorUnits,
		)
		if err != nil {
			return err
		}
		if err := u.itemRepo.Create(ctx, i); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		if err := u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "OrderItem", AggregateID: i.OrderItemID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		}); err != nil {
			return err
		}
		created = i
		return nil
	})
	return created, err
}

func (u *orderUsecase) ListOrderItems(ctx context.Context, orderID string) ([]*orderitem.OrderItem, error) {
	return u.itemRepo.ListByOrder(ctx, orderID)
}

func (u *orderUsecase) ValidateOrder(ctx context.Context, tenantID, orderID string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		o, err := u.orderRepo.GetByID(ctx, tenantID, orderID)
		if err != nil {
			return err
		}
		if o == nil {
			return errors.New("order not found")
		}
		event, err := o.BeginValidation(o.CorrelationID, ucActor)
		if err != nil {
			return err
		}
		if err := u.orderRepo.Update(ctx, o); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "Order", AggregateID: o.OrderID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		})
	})
}

func (u *orderUsecase) ConfirmOrder(ctx context.Context, tenantID, orderID string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		o, err := u.orderRepo.GetByID(ctx, tenantID, orderID)
		if err != nil {
			return err
		}
		if o == nil {
			return errors.New("order not found")
		}
		event, err := o.Confirm(o.CorrelationID, ucActor)
		if err != nil {
			return err
		}
		if err := u.orderRepo.Update(ctx, o); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "Order", AggregateID: o.OrderID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		})
	})
}

func (u *orderUsecase) StartProvisioning(ctx context.Context, tenantID, orderID string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		o, err := u.orderRepo.GetByID(ctx, tenantID, orderID)
		if err != nil {
			return err
		}
		if o == nil {
			return errors.New("order not found")
		}
		event, err := o.StartProvisioning(o.CorrelationID, ucActor)
		if err != nil {
			return err
		}
		if err := u.orderRepo.Update(ctx, o); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "Order", AggregateID: o.OrderID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		})
	})
}

func (u *orderUsecase) CompleteOrder(ctx context.Context, tenantID, orderID string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		o, err := u.orderRepo.GetByID(ctx, tenantID, orderID)
		if err != nil {
			return err
		}
		if o == nil {
			return errors.New("order not found")
		}
		event, err := o.Complete(o.CorrelationID, "", ucActor)
		if err != nil {
			return err
		}
		if err := u.orderRepo.Update(ctx, o); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "Order", AggregateID: o.OrderID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		})
	})
}

func (u *orderUsecase) ActivateOrder(ctx context.Context, tenantID, orderID string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		o, err := u.orderRepo.GetByID(ctx, tenantID, orderID)
		if err != nil {
			return err
		}
		if o == nil {
			return errors.New("order not found")
		}
		event, err := o.Activate(o.CorrelationID, "", ucActor)
		if err != nil {
			return err
		}
		if err := u.orderRepo.Update(ctx, o); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "Order", AggregateID: o.OrderID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		})
	})
}

func (u *orderUsecase) FailOrder(ctx context.Context, tenantID, orderID, reason string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		o, err := u.orderRepo.GetByID(ctx, tenantID, orderID)
		if err != nil {
			return err
		}
		if o == nil {
			return errors.New("order not found")
		}
		event, err := o.Fail(reason, o.CorrelationID, ucActor)
		if err != nil {
			return err
		}
		if err := u.orderRepo.Update(ctx, o); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "Order", AggregateID: o.OrderID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		})
	})
}

func (u *orderUsecase) CancelOrder(ctx context.Context, tenantID, orderID, reason string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		o, err := u.orderRepo.GetByID(ctx, tenantID, orderID)
		if err != nil {
			return err
		}
		if o == nil {
			return errors.New("order not found")
		}
		event, err := o.Cancel(reason, o.CorrelationID, ucActor)
		if err != nil {
			return err
		}
		if err := u.orderRepo.Update(ctx, o); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "Order", AggregateID: o.OrderID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		})
	})
}
