package customer

import (
	"context"
	"errors"

	"zoikonex/customer-account/internal/domain/customer"
	"zoikonex/customer-account/internal/domain/outbox"
)

// fakeCustomerRepo is an in-memory stand-in for customer.CustomerRepository.
type fakeCustomerRepo struct {
	customers   map[string]*customer.Customer
	createErr   error
	getErr      error
	updateErr   error
	listErr     error
	updateCalls int
}

func newFakeCustomerRepo() *fakeCustomerRepo {
	return &fakeCustomerRepo{customers: map[string]*customer.Customer{}}
}

func (f *fakeCustomerRepo) Create(ctx context.Context, c *customer.Customer) error {
	if f.createErr != nil {
		return f.createErr
	}
	cp := *c
	f.customers[c.CustomerID] = &cp
	return nil
}

func (f *fakeCustomerRepo) GetByID(ctx context.Context, tenantID, customerID string) (*customer.Customer, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	c, ok := f.customers[customerID]
	if !ok || c.TenantID != tenantID {
		return nil, nil
	}
	cp := *c
	return &cp, nil
}

func (f *fakeCustomerRepo) Update(ctx context.Context, c *customer.Customer) error {
	f.updateCalls++
	if f.updateErr != nil {
		return f.updateErr
	}
	if _, ok := f.customers[c.CustomerID]; !ok {
		return errors.New("not found")
	}
	cp := *c
	f.customers[c.CustomerID] = &cp
	return nil
}

func (f *fakeCustomerRepo) List(ctx context.Context, tenantID string) ([]customer.Customer, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	var out []customer.Customer
	for _, c := range f.customers {
		if c.TenantID == tenantID {
			out = append(out, *c)
		}
	}
	return out, nil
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
