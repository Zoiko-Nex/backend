package provisioning

import (
	"context"
	"errors"

	"zoikonex/order-management-provisioning/internal/domain/order"
	"zoikonex/order-management-provisioning/internal/domain/outbox"
	"zoikonex/order-management-provisioning/internal/domain/provisioning"
	"zoikonex/order-management-provisioning/internal/domain/sim"
)

// fakeProvisioningRepo is an in-memory stand-in for provisioning.ProvisioningRepository.
type fakeProvisioningRepo struct {
	records     map[string]*provisioning.ProvisioningRecord
	createErr   error
	getErr      error
	updateErr   error
	listErr     error
	updateCalls int
}

func newFakeProvisioningRepo() *fakeProvisioningRepo {
	return &fakeProvisioningRepo{records: map[string]*provisioning.ProvisioningRecord{}}
}

func (f *fakeProvisioningRepo) Create(ctx context.Context, p *provisioning.ProvisioningRecord) error {
	if f.createErr != nil {
		return f.createErr
	}
	cp := *p
	f.records[p.ProvisioningID] = &cp
	return nil
}

func (f *fakeProvisioningRepo) GetByID(ctx context.Context, tenantID, provisioningID string) (*provisioning.ProvisioningRecord, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	p, ok := f.records[provisioningID]
	if !ok || p.TenantID != tenantID {
		return nil, nil
	}
	cp := *p
	return &cp, nil
}

func (f *fakeProvisioningRepo) GetByIDForUpdate(ctx context.Context, tenantID, provisioningID string) (*provisioning.ProvisioningRecord, error) {
	return f.GetByID(ctx, tenantID, provisioningID)
}

func (f *fakeProvisioningRepo) GetByOrderID(ctx context.Context, tenantID, orderID string) (*provisioning.ProvisioningRecord, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	for _, p := range f.records {
		if p.TenantID == tenantID && p.OrderID == orderID {
			cp := *p
			return &cp, nil
		}
	}
	return nil, nil
}

func (f *fakeProvisioningRepo) Update(ctx context.Context, p *provisioning.ProvisioningRecord) error {
	f.updateCalls++
	if f.updateErr != nil {
		return f.updateErr
	}
	if _, ok := f.records[p.ProvisioningID]; !ok {
		return errors.New("not found")
	}
	cp := *p
	f.records[p.ProvisioningID] = &cp
	return nil
}

func (f *fakeProvisioningRepo) ListByCustomer(ctx context.Context, tenantID, customerID string, limit, offset int) ([]*provisioning.ProvisioningRecord, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	var out []*provisioning.ProvisioningRecord
	for _, p := range f.records {
		if p.TenantID == tenantID && p.CustomerID == customerID {
			cp := *p
			out = append(out, &cp)
		}
	}
	return out, nil
}

// fakeSIMRepo is an in-memory stand-in for sim.SIMRepository.
type fakeSIMRepo struct {
	sims        map[string]*sim.SIMRecord
	createErr   error
	getErr      error
	updateErr   error
	listErr     error
	updateCalls int
}

func newFakeSIMRepo() *fakeSIMRepo {
	return &fakeSIMRepo{sims: map[string]*sim.SIMRecord{}}
}

func (f *fakeSIMRepo) Create(ctx context.Context, s *sim.SIMRecord) error {
	if f.createErr != nil {
		return f.createErr
	}
	cp := *s
	f.sims[s.SIMID] = &cp
	return nil
}

func (f *fakeSIMRepo) GetByID(ctx context.Context, tenantID, simID string) (*sim.SIMRecord, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	s, ok := f.sims[simID]
	if !ok || s.TenantID != tenantID {
		return nil, nil
	}
	cp := *s
	return &cp, nil
}

func (f *fakeSIMRepo) GetByICCID(ctx context.Context, tenantID, iccid string) (*sim.SIMRecord, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	for _, s := range f.sims {
		if s.TenantID == tenantID && s.ICCID == iccid {
			cp := *s
			return &cp, nil
		}
	}
	return nil, nil
}

func (f *fakeSIMRepo) GetByMSISDN(ctx context.Context, tenantID, msisdn string) (*sim.SIMRecord, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	for _, s := range f.sims {
		if s.TenantID == tenantID && s.MSISDN == msisdn {
			cp := *s
			return &cp, nil
		}
	}
	return nil, nil
}

func (f *fakeSIMRepo) Update(ctx context.Context, s *sim.SIMRecord) error {
	f.updateCalls++
	if f.updateErr != nil {
		return f.updateErr
	}
	if _, ok := f.sims[s.SIMID]; !ok {
		return errors.New("not found")
	}
	cp := *s
	f.sims[s.SIMID] = &cp
	return nil
}

func (f *fakeSIMRepo) Holders(_ context.Context, _, by, value string) ([]string, error) {
	return []string{by + " " + value}, nil
}

func (f *fakeSIMRepo) ListByCustomer(ctx context.Context, tenantID, customerID string, limit, offset int) ([]*sim.SIMRecord, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	var out []*sim.SIMRecord
	for _, s := range f.sims {
		if s.TenantID == tenantID && s.AssignedCustomerID == customerID {
			cp := *s
			out = append(out, &cp)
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

// fakeOrderLookup is an in-memory, tenant-scoped stand-in for OrderLookup.
type fakeOrderLookup struct {
	orders map[string]*order.Order
	calls  int
	// err, when set, is returned by every lookup (the order store is unavailable).
	err error
}

type fakeSubscriberOwnershipLookup struct {
	err                                           error
	calls                                         int
	tenantID, subscriberID, customerID, accountID string
}

func (f *fakeSubscriberOwnershipLookup) ValidateSubscriberOwnership(_ context.Context, tenantID, subscriberID, customerID, accountID string) error {
	f.calls++
	f.tenantID, f.subscriberID, f.customerID, f.accountID = tenantID, subscriberID, customerID, accountID
	return f.err
}

// ordersOwnedBy returns a lookup holding the given order ids, all owned by tenantID
// and recorded against customer cust_1 / account acc_1 (the ids the existing
// provisioning tests pass).
func ordersOwnedBy(tenantID string, orderIDs ...string) *fakeOrderLookup {
	f := &fakeOrderLookup{orders: map[string]*order.Order{}}
	for _, id := range orderIDs {
		f.orders[id] = &order.Order{OrderID: id, TenantID: tenantID, CustomerID: "cust_1", AccountID: "acc_1", SubscriberID: "sub"}
	}
	return f
}

func (f *fakeOrderLookup) GetByID(_ context.Context, tenantID, orderID string) (*order.Order, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	o, ok := f.orders[orderID]
	if !ok || o.TenantID != tenantID {
		return nil, nil
	}
	cp := *o
	return &cp, nil
}
