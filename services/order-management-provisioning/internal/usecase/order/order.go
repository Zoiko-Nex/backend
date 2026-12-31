package order

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"zoikonex/order-management-provisioning/internal/brandselling"
	"zoikonex/order-management-provisioning/internal/catalogue"
	"zoikonex/order-management-provisioning/internal/customeraccount"
	"zoikonex/order-management-provisioning/internal/domain/manualtask"
	"zoikonex/order-management-provisioning/internal/domain/order"
	"zoikonex/order-management-provisioning/internal/domain/orderitem"
	"zoikonex/order-management-provisioning/internal/domain/outbox"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	"zoikonex/order-management-provisioning/internal/usecase/fulfilmentgate"
	manualtaskuc "zoikonex/order-management-provisioning/internal/usecase/manualtask"
)

// ucActor identifies the order usecase as the source/actor when no end-user
// subject is propagated. defaultResidencyRegion mirrors the migration default;
// ZN-ADR-007 requires production to resolve residency from tenant config.
const (
	ucActor                = "order-management-usecase"
	defaultResidencyRegion = "us-east-1"
)

// actorOf returns the verified subject the transport bound to ctx (the JWT
// "sub"), which is recorded as created_by/updated_by. ucActor is used only when
// no subject is present, i.e. a system-initiated call with no end user.
func actorOf(ctx context.Context) string {
	if a := pgstore.GetActorID(ctx); a != "" {
		return a
	}
	return ucActor
}

var (
	// ErrOrderNotFound is returned when the order does not exist for the caller's
	// tenant. Another tenant's order is deliberately indistinguishable from a
	// missing one, so its existence is not disclosed. The message matches the
	// "order not found" errors used by the lifecycle methods below.
	ErrOrderNotFound = errors.New("order not found")
	// ErrMissingTenant is returned when no tenant identity reached the usecase.
	// The delivery layer derives it from an authenticated principal; an empty
	// value means that did not happen, and nothing is read or written.
	ErrMissingTenant              = errors.New("tenant identity is required")
	ErrCustomerAccountNotOwned    = customeraccount.ErrNotOwned
	ErrOwnershipLookupUnavailable = customeraccount.ErrLookupUnavailable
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

	// AddOrderItem adds a line to an order owned by tenantID. It returns
	// ErrOrderNotFound, and writes nothing, if the order is not that tenant's.
	AddOrderItem(ctx context.Context,
		tenantID, itemID, orderID, productID, offerID, catalogVersionID,
		currencyCode, correlationID, traceID string,
		quantity int,
		amountMinorUnits int64,
	) (*orderitem.OrderItem, error)

	// ListOrderItems lists the lines of an order owned by tenantID. It returns
	// ErrOrderNotFound if the order is not that tenant's.
	ListOrderItems(ctx context.Context, tenantID, orderID string) ([]*orderitem.OrderItem, error)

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
	ownership  customeraccount.OwnershipValidator
	// manual is the manual fulfilment task store (issue #68). When set, an
	// order with an open manual task cannot be activated through the generic
	// path, and failing or cancelling the order cancels its open tasks in the
	// same transaction. Production always sets it (cmd/server/main.go).
	manual *manualtaskuc.Store
	// fulfilment is the product routing activation check (issue #70),
	// attached with WithFulfilmentGate. When set, ActivateOrder for a brand
	// enrolled in product routing is refused until every product is
	// fulfilled. Brands that are not enrolled are unaffected.
	fulfilment *fulfilmentgate.Gate
	// sellability asks the catalogue whether a product may be sold (issue
	// #226), attached with WithSellability. Nil refuses every item: an item
	// is added only when the catalogue answers sellable.
	sellability catalogue.SellabilityChecker
	// selling asks whether the brand may make a new sale (closure item 40).
	// Production always sets it (cmd/server/main.go).
	selling brandselling.Checker
}

// WithSellingCheck refuses new sales of a brand that waits for its setup.
func WithSellingCheck(u OrderUsecase, c brandselling.Checker) OrderUsecase {
	if ou, ok := u.(*orderUsecase); ok {
		ou.selling = c
	}
	return u
}

// WithSellability attaches the catalogue sellability check to a usecase built
// by NewOrderUsecase or NewOrderUsecaseWithManualTasks. Without it AddOrderItem
// refuses every item (catalogue.ErrSellabilityUnavailable).
func WithSellability(u OrderUsecase, c catalogue.SellabilityChecker) OrderUsecase {
	if ou, ok := u.(*orderUsecase); ok {
		ou.sellability = c
	}
	return u
}

// WithFulfilmentGate attaches the product routing activation check to a
// usecase built by NewOrderUsecase or NewOrderUsecaseWithManualTasks. It
// returns the same usecase.
func WithFulfilmentGate(u OrderUsecase, g *fulfilmentgate.Gate) OrderUsecase {
	if ou, ok := u.(*orderUsecase); ok {
		ou.fulfilment = g
	}
	return u
}

// NewOrderUsecaseWithManualTasks is NewOrderUsecase with the manual fulfilment
// queue attached (see orderUsecase.manual).
func NewOrderUsecaseWithManualTasks(
	manual manualtaskuc.Store,
	orderRepo order.OrderRepository,
	itemRepo orderitem.OrderItemRepository,
	outboxRepo outbox.OutboxRepository,
	txManager pgstore.TxManager,
	ownership ...customeraccount.OwnershipValidator,
) OrderUsecase {
	uc := NewOrderUsecase(orderRepo, itemRepo, outboxRepo, txManager, ownership...).(*orderUsecase)
	uc.manual = &manual
	return uc
}

// openManualTasks returns the order's open manual tasks, locked. The order row
// must already be locked by the caller (lock order: order → task).
func (u *orderUsecase) openManualTasks(ctx context.Context, tenantID, orderID string) ([]*manualtask.Task, error) {
	if u.manual == nil {
		return nil, nil
	}
	return u.manual.Tasks.ListOpenByOrderForUpdate(ctx, tenantID, orderID)
}

func NewOrderUsecase(
	orderRepo order.OrderRepository,
	itemRepo orderitem.OrderItemRepository,
	outboxRepo outbox.OutboxRepository,
	txManager pgstore.TxManager,
	ownership ...customeraccount.OwnershipValidator,
) OrderUsecase {
	var validator customeraccount.OwnershipValidator
	if len(ownership) > 0 {
		validator = ownership[0]
	}
	return &orderUsecase{
		orderRepo:  orderRepo,
		itemRepo:   itemRepo,
		outboxRepo: outboxRepo,
		txManager:  txManager,
		ownership:  validator,
	}
}

func (u *orderUsecase) CreateOrder(ctx context.Context,
	id, tenantID, brandID, customerID, accountID, subscriberID,
	orderType, catalogVersionID, policyVersionID, jurisdictionCode,
	countryCode, currencyCode, correlationID, traceID string,
) (*order.Order, error) {
	if tenantID == "" {
		return nil, ErrMissingTenant
	}
	if u.ownership == nil {
		return nil, ErrOwnershipLookupUnavailable
	}
	if err := u.ownership.ValidateOwnership(ctx, tenantID, customerID, accountID); err != nil {
		return nil, err
	}
	if u.selling != nil && order.Sells(orderType) {
		if err := u.selling.CheckSelling(ctx, tenantID, brandID); err != nil {
			return nil, err
		}
	}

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
			newWorkflowID(), correlationID, correlationID, traceID, ucActor, actorOf(ctx),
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
	tenantID, itemID, orderID, productID, offerID, catalogVersionID,
	currencyCode, correlationID, traceID string,
	quantity int,
	amountMinorUnits int64,
) (*orderitem.OrderItem, error) {
	if tenantID == "" {
		return nil, ErrMissingTenant
	}
	// Issue #226: only a product the catalogue says is sellable is ordered,
	// whoever the caller and whatever product id they supply. Asked before
	// the transaction so no lock is held during the call. An empty product id
	// is left to domain validation (ErrMissingProductID).
	// Issue #230: a new order item also needs the product to be ACTIVE in the
	// catalogue. Only here: provisioning keeps the sellability check alone, so
	// an order accepted before its product was retired is still provisioned.
	if productID != "" {
		if err := catalogue.CheckOrder(ctx, u.sellability, tenantID, productID); err != nil {
			return nil, err
		}
	}
	var created *orderitem.OrderItem
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		// The parent order must belong to the caller's tenant. Checked inside the
		// transaction, before anything is written.
		//
		// Locked (issue #70): the item insert serialises with ActivateOrder and
		// manual task completion, which lock the order row first too, so the
		// activation check never reads a product set that a concurrent insert
		// then changes. Lock order is the same everywhere: order row first. The
		// lock is held until this transaction commits or rolls back.
		o, err := u.orderRepo.GetByIDForUpdate(ctx, tenantID, orderID)
		if err != nil {
			return err
		}
		if o == nil {
			return ErrOrderNotFound
		}
		// An enrolled brand's order accepts no items once it has progressed
		// beyond CONFIRMED. Brands that are not enrolled are unaffected.
		if u.fulfilment != nil {
			if err := u.fulfilment.CheckItemAddition(ctx, o); err != nil {
				return err
			}
		}
		i := &orderitem.OrderItem{TenantID: o.TenantID}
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

func (u *orderUsecase) ListOrderItems(ctx context.Context, tenantID, orderID string) ([]*orderitem.OrderItem, error) {
	if tenantID == "" {
		return nil, ErrMissingTenant
	}
	o, err := u.orderRepo.GetByID(ctx, tenantID, orderID)
	if err != nil {
		return nil, err
	}
	if o == nil {
		return nil, ErrOrderNotFound
	}
	// The item query is tenant-filtered on its own as well, not only through the
	// parent-order check above.
	return u.itemRepo.ListByOrder(ctx, tenantID, orderID)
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
		event, err := o.BeginValidation(o.CorrelationID, actorOf(ctx))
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
		event, err := o.Confirm(o.CorrelationID, actorOf(ctx))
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
		event, err := o.StartProvisioning(o.CorrelationID, actorOf(ctx))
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
		event, err := o.Complete(o.CorrelationID, "", actorOf(ctx))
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
		// Locked: serialises with manual task creation and completion, which
		// lock the order row first too.
		o, err := u.orderRepo.GetByIDForUpdate(ctx, tenantID, orderID)
		if err != nil {
			return err
		}
		if o == nil {
			return errors.New("order not found")
		}
		open, err := u.openManualTasks(ctx, tenantID, orderID)
		if err != nil {
			return err
		}
		if len(open) > 0 {
			return manualtask.ErrManualFulfilmentRequired
		}
		// Issue #70: an enrolled brand's order is activated only when every
		// product is fulfilled on its registered route. Nothing in the request
		// (such as a provider reference) is consulted.
		if u.fulfilment != nil {
			if err := u.fulfilment.CheckActivation(ctx, o); err != nil {
				return err
			}
		}
		event, err := o.Activate(o.CorrelationID, "", actorOf(ctx))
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
		// Locked: serialises with manual task creation and completion, which
		// lock the order row first too.
		o, err := u.orderRepo.GetByIDForUpdate(ctx, tenantID, orderID)
		if err != nil {
			return err
		}
		if o == nil {
			return errors.New("order not found")
		}
		open, err := u.openManualTasks(ctx, tenantID, orderID)
		if err != nil {
			return err
		}
		if len(open) > 0 {
			if err := u.manual.CancelOpen(ctx, open, actorOf(ctx), "order failed: "+reason, time.Now().UTC()); err != nil {
				return err
			}
		}
		event, err := o.Fail(reason, o.CorrelationID, actorOf(ctx))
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
		// Locked: serialises with manual task creation and completion, which
		// lock the order row first too.
		o, err := u.orderRepo.GetByIDForUpdate(ctx, tenantID, orderID)
		if err != nil {
			return err
		}
		if o == nil {
			return errors.New("order not found")
		}
		open, err := u.openManualTasks(ctx, tenantID, orderID)
		if err != nil {
			return err
		}
		if len(open) > 0 {
			if err := u.manual.CancelOpen(ctx, open, actorOf(ctx), "order cancelled: "+reason, time.Now().UTC()); err != nil {
				return err
			}
		}
		event, err := o.Cancel(reason, o.CorrelationID, actorOf(ctx))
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
