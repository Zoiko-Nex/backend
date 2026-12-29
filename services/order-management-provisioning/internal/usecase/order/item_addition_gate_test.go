package order

// Issue #70: AddOrderItem locks the order row and, for a brand enrolled in
// product fulfilment routing, refuses new items once the order has progressed
// beyond CONFIRMED. The row-lock interleavings with activation are exercised
// against PostgreSQL in
// internal/repository/postgres/fulfilmentroute_integration_test.go.

import (
	"context"
	"errors"
	"testing"

	"zoikonex/order-management-provisioning/internal/domain/fulfilmentroute"
	"zoikonex/order-management-provisioning/internal/domain/order"
	"zoikonex/order-management-provisioning/internal/usecase/fulfilmentgate"
)

const (
	gateTenant      = "tn_1"
	enrolledBrand   = "brand_enrolled"
	unenrolledBrand = "brand_plain"
)

// enrolmentRepo answers IsEnrolled only; AddOrderItem never needs a policy.
type enrolmentRepo struct {
	enrolled map[string]bool // brand -> enrolled
	err      error
	calls    int
}

func (r *enrolmentRepo) IsEnrolled(_ context.Context, tenantID, brandID string) (bool, error) {
	r.calls++
	if r.err != nil {
		return false, r.err
	}
	return tenantID == gateTenant && r.enrolled[brandID], nil
}

func (r *enrolmentRepo) GetActive(context.Context, string, string, string) (*fulfilmentroute.Policy, error) {
	return nil, errors.New("not used by AddOrderItem")
}

// lockingOrderRepo records which read AddOrderItem uses.
type lockingOrderRepo struct {
	*fakeOrderRepo
	plainReads, lockedReads int
}

func (r *lockingOrderRepo) GetByID(ctx context.Context, tenantID, orderID string) (*order.Order, error) {
	r.plainReads++
	return r.fakeOrderRepo.GetByID(ctx, tenantID, orderID)
}

func (r *lockingOrderRepo) GetByIDForUpdate(ctx context.Context, tenantID, orderID string) (*order.Order, error) {
	r.lockedReads++
	return r.fakeOrderRepo.GetByID(ctx, tenantID, orderID)
}

type itemGateRig struct {
	orders  *lockingOrderRepo
	items   *fakeOrderItemRepo
	outbox  *fakeOutboxRepo
	enrol   *enrolmentRepo
	uc      OrderUsecase
	orderID string
}

func newItemGateRig(t *testing.T, brand, status string, withGate bool) *itemGateRig {
	t.Helper()
	r := &itemGateRig{
		orders:  &lockingOrderRepo{fakeOrderRepo: newFakeOrderRepo()},
		items:   newFakeOrderItemRepo(),
		outbox:  &fakeOutboxRepo{},
		enrol:   &enrolmentRepo{enrolled: map[string]bool{enrolledBrand: true}},
		orderID: "ord_1",
	}
	r.orders.orders[r.orderID] = &order.Order{OrderID: r.orderID, TenantID: gateTenant, BrandID: brand, Status: status}
	r.uc = WithSellability(NewOrderUsecase(r.orders, r.items, r.outbox, &fakeTxManager{}), allowSellable{})
	if withGate {
		r.uc = WithFulfilmentGate(r.uc, &fulfilmentgate.Gate{Policies: r.enrol})
	}
	return r
}

func (r *itemGateRig) add(itemID string) error {
	_, err := r.uc.AddOrderItem(context.Background(),
		gateTenant, itemID, r.orderID, "prod_new", "offer_1", "cat_v1", "USD",
		"cor_1", "trace_1", 1, 1000)
	return err
}

func (r *itemGateRig) assertWritten(t *testing.T, itemID string) {
	t.Helper()
	if _, ok := r.items.items[itemID]; !ok {
		t.Fatalf("item %s was not persisted", itemID)
	}
	if len(r.outbox.messages) != 1 {
		t.Fatalf("expected one outbox event, got %d", len(r.outbox.messages))
	}
}

func (r *itemGateRig) assertNothingWritten(t *testing.T) {
	t.Helper()
	if len(r.items.items) != 0 || len(r.outbox.messages) != 0 {
		t.Fatalf("a refused addition wrote items=%d outbox=%d", len(r.items.items), len(r.outbox.messages))
	}
}

func TestAddOrderItemLocksTheOrderRow(t *testing.T) {
	for _, withGate := range []bool{false, true} {
		r := newItemGateRig(t, unenrolledBrand, order.StatusPending, withGate)
		if err := r.add("item_1"); err != nil {
			t.Fatalf("gate=%v: %v", withGate, err)
		}
		if r.orders.lockedReads != 1 || r.orders.plainReads != 0 {
			t.Fatalf("gate=%v: AddOrderItem must read the order with GetByIDForUpdate only (locked=%d plain=%d)",
				withGate, r.orders.lockedReads, r.orders.plainReads)
		}
	}
}

func TestEnrolledBrandCanAddItemsUpToConfirmed(t *testing.T) {
	for _, status := range []string{order.StatusPending, order.StatusValidating, order.StatusConfirmed} {
		t.Run(status, func(t *testing.T) {
			r := newItemGateRig(t, enrolledBrand, status, true)
			if err := r.add("item_1"); err != nil {
				t.Fatalf("an enrolled brand's %s order must accept items: %v", status, err)
			}
			r.assertWritten(t, "item_1")
			if r.enrol.calls != 1 {
				t.Fatalf("enrolment was not consulted (calls=%d)", r.enrol.calls)
			}
		})
	}
}

func TestEnrolledBrandCannotAddItemsBeyondConfirmed(t *testing.T) {
	// PROVISIONING, ACTIVE and COMPLETED follow CONFIRMED in the state machine;
	// FAILED and CANCELLED are terminal; an unknown status fails closed.
	for _, status := range []string{
		order.StatusProvisioning, order.StatusActive, order.StatusCompleted,
		order.StatusFailed, order.StatusCancelled, "SOMETHING_NEW",
	} {
		t.Run(status, func(t *testing.T) {
			r := newItemGateRig(t, enrolledBrand, status, true)
			err := r.add("item_1")
			if !errors.Is(err, fulfilmentgate.ErrOrderItemsClosed) {
				t.Fatalf("an enrolled brand's %s order must refuse items with ErrOrderItemsClosed, got %v", status, err)
			}
			r.assertNothingWritten(t)
			if r.orders.lockedReads != 1 {
				t.Fatalf("the status was not checked under the order lock")
			}
		})
	}
}

func TestNonEnrolledBrandKeepsExistingItemBehaviour(t *testing.T) {
	// Every status, with and without the gate wired: the state of the order
	// is not consulted for a brand that is not enrolled, as before #70.
	statuses := []string{
		order.StatusPending, order.StatusValidating, order.StatusConfirmed,
		order.StatusProvisioning, order.StatusActive, order.StatusCompleted,
		order.StatusFailed, order.StatusCancelled,
	}
	for _, withGate := range []bool{false, true} {
		for _, status := range statuses {
			r := newItemGateRig(t, unenrolledBrand, status, withGate)
			if err := r.add("item_1"); err != nil {
				t.Fatalf("gate=%v status=%s: a non-enrolled brand's item was refused: %v", withGate, status, err)
			}
			r.assertWritten(t, "item_1")
		}
	}
}

func TestAddOrderItemFailsClosedWhenEnrolmentCannotBeRead(t *testing.T) {
	r := newItemGateRig(t, enrolledBrand, order.StatusPending, true)
	r.enrol.err = errors.New("db down")
	err := r.add("item_1")
	if !errors.Is(err, fulfilmentroute.ErrRoutingUnavailable) {
		t.Fatalf("expected ErrRoutingUnavailable, got %v", err)
	}
	r.assertNothingWritten(t)

	// A gate wired without its policy repository is misconfiguration: refuse.
	r = newItemGateRig(t, unenrolledBrand, order.StatusPending, false)
	r.uc = WithFulfilmentGate(r.uc, &fulfilmentgate.Gate{})
	if err := r.add("item_1"); !errors.Is(err, fulfilmentroute.ErrRoutingUnavailable) {
		t.Fatalf("expected ErrRoutingUnavailable for a gate without Policies, got %v", err)
	}
	r.assertNothingWritten(t)
}

func TestAddOrderItemStillHidesAnotherTenantsOrder(t *testing.T) {
	r := newItemGateRig(t, enrolledBrand, order.StatusPending, true)
	_, err := r.uc.AddOrderItem(context.Background(),
		"tn_other", "item_1", r.orderID, "prod_new", "", "cat_v1", "USD", "cor", "trace", 1, 100)
	if !errors.Is(err, ErrOrderNotFound) {
		t.Fatalf("expected ErrOrderNotFound, got %v", err)
	}
	if r.enrol.calls != 0 {
		t.Fatalf("enrolment was consulted for another tenant's order")
	}
	r.assertNothingWritten(t)
}
