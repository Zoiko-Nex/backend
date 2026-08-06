package order

import (
	"context"
	"errors"

	"zoikonex/order-management-provisioning/internal/domain/order"
	"zoikonex/order-management-provisioning/internal/domain/orderitem"
	"zoikonex/order-management-provisioning/internal/domain/outbox"
)

// fakeOrderRepo is an in-memory stand-in for order.OrderRepository.
type fakeOrderRepo struct {
	orders      map[string]*order.Order
	createErr   error
	getErr      error
	updateErr   error
	listErr     error
	updateCalls int
}

func newFakeOrderRepo() *fakeOrderRepo {
	return &fakeOrderRepo{orders: map[string]*order.Order{}}
}

func (f *fakeOrderRepo) Create(ctx context.Context, o *order.Order) error {
	if f.createErr != nil {
		return f.createErr
	}
	cp := *o
	f.orders[o.OrderID] = &cp
	return nil
}

func (f *fakeOrderRepo) GetByID(ctx context.Context, tenantID, orderID string) (*order.Order, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	o, ok := f.orders[orderID]
	if !ok || o.TenantID != tenantID {
		return nil, nil
	}
	cp := *o
	return &cp, nil
}

func (f *fakeOrderRepo) Update(ctx context.Context, o *order.Order) error {
	f.updateCalls++
	if f.updateErr != nil {
		return f.updateErr
	}
	if _, ok := f.orders[o.OrderID]; !ok {
		return errors.New("not found")
	}
	cp := *o
	f.orders[o.OrderID] = &cp
	return nil
}

func (f *fakeOrderRepo) ListByAccount(ctx context.Context, tenantID, accountID string, limit, offset int) ([]*order.Order, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	var out []*order.Order
	for _, o := range f.orders {
		if o.TenantID == tenantID && o.AccountID == accountID {
			cp := *o
			out = append(out, &cp)
		}
	}
	return out, nil
}

func (f *fakeOrderRepo) ListByCustomer(ctx context.Context, tenantID, customerID string, limit, offset int) ([]*order.Order, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	var out []*order.Order
	for _, o := range f.orders {
		if o.TenantID == tenantID && o.CustomerID == customerID {
			cp := *o
			out = append(out, &cp)
		}
	}
	return out, nil
}

func (f *fakeOrderRepo) ListByTenant(ctx context.Context, tenantID, brandID string, limit, offset int) ([]*order.Order, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	var out []*order.Order
	for _, o := range f.orders {
		if o.TenantID == tenantID && (brandID == "" || o.BrandID == brandID) {
			cp := *o
			out = append(out, &cp)
		}
	}
	return out, nil
}

// fakeOrderItemRepo is an in-memory stand-in for orderitem.OrderItemRepository.
type fakeOrderItemRepo struct {
	items     map[string]*orderitem.OrderItem
	createErr error
	listErr   error
	getErr    error
}

func newFakeOrderItemRepo() *fakeOrderItemRepo {
	return &fakeOrderItemRepo{items: map[string]*orderitem.OrderItem{}}
}

func (f *fakeOrderItemRepo) Create(ctx context.Context, i *orderitem.OrderItem) error {
	if f.createErr != nil {
		return f.createErr
	}
	cp := *i
	f.items[i.OrderItemID] = &cp
	return nil
}

func (f *fakeOrderItemRepo) ListByOrder(ctx context.Context, orderID string) ([]*orderitem.OrderItem, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	var out []*orderitem.OrderItem
	for _, i := range f.items {
		if i.OrderID == orderID {
			cp := *i
			out = append(out, &cp)
		}
	}
	return out, nil
}

func (f *fakeOrderItemRepo) GetByID(ctx context.Context, orderItemID string) (*orderitem.OrderItem, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	i, ok := f.items[orderItemID]
	if !ok {
		return nil, nil
	}
	cp := *i
	return &cp, nil
}

// fakeOutboxRepo is an in-memory stand-in for outbox.OutboxRepository.
type fakeOutboxRepo struct {
	messages  []*outbox.Outbox
	createErr error
}

func (f *fakeOutboxRepo) Create(ctx context.Context, msg *outbox.Outbox) error {
	if f.createErr != nil {
		return f.createErr
	}
	f.messages = append(f.messages, msg)
	return nil
}

func (f *fakeOutboxRepo) GetPending(ctx context.Context, limit int) ([]outbox.Outbox, error) {
	return nil, nil
}

func (f *fakeOutboxRepo) MarkProcessed(ctx context.Context, id string) error {
	return nil
}

// fakeTxManager runs the given function inline, with no real transaction semantics.
type fakeTxManager struct{}

func (f *fakeTxManager) WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	return fn(ctx)
}
