//go:build integration

package postgres_test

// Issue #70: order item addition and order activation serialise on the order
// row lock in PostgreSQL. Each test pauses one transaction while it holds the
// lock, proves through pg_stat_activity that the other is blocked on a row
// lock (not merely slow), then releases it. Synthetic data only.

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"zoikonex/order-management-provisioning/internal/domain/fulfilmentroute"
	"zoikonex/order-management-provisioning/internal/domain/order"
	"zoikonex/order-management-provisioning/internal/domain/orderitem"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	"zoikonex/order-management-provisioning/internal/usecase/fulfilmentgate"
	ucmanual "zoikonex/order-management-provisioning/internal/usecase/manualtask"
	ucorder "zoikonex/order-management-provisioning/internal/usecase/order"
	ucprov "zoikonex/order-management-provisioning/internal/usecase/provisioning"
)

const lockTestTimeout = 15 * time.Second

// pausePoint blocks the first caller of hit until release is closed, after
// closing reached. Later callers pass straight through.
type pausePoint struct {
	reached, release chan struct{}
	once             sync.Once
}

func newPausePoint() *pausePoint {
	return &pausePoint{reached: make(chan struct{}), release: make(chan struct{})}
}

func (p *pausePoint) hit() {
	first := false
	p.once.Do(func() { first = true })
	if first {
		close(p.reached)
		<-p.release
	}
}

// pausingItems pauses ActivateOrder inside the activation check, after the
// order row is locked.
type pausingItems struct {
	fulfilmentgate.ItemLister
	p *pausePoint
}

func (l pausingItems) ListByOrder(ctx context.Context, tenantID, orderID string) ([]*orderitem.OrderItem, error) {
	l.p.hit()
	return l.ItemLister.ListByOrder(ctx, tenantID, orderID)
}

// pausingPolicies pauses AddOrderItem inside its enrolment check, after the
// order row is locked.
type pausingPolicies struct {
	fulfilmentroute.Repository
	p *pausePoint
}

func (r pausingPolicies) IsEnrolled(ctx context.Context, tenantID, brandID string) (bool, error) {
	r.p.hit()
	return r.Repository.IsEnrolled(ctx, tenantID, brandID)
}

func await[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(lockTestTimeout):
		t.Fatalf("timed out waiting for %s", what)
		panic("unreachable")
	}
}

func awaitClosed(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(lockTestTimeout):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// waitForLockWaiter returns once a backend of this database is waiting on a
// lock held by another backend while running a statement that contains
// stmtLike (an SQL LIKE pattern).
func waitForLockWaiter(t *testing.T, e env, stmtLike string) {
	t.Helper()
	deadline := time.Now().Add(lockTestTimeout)
	for time.Now().Before(deadline) {
		var n int
		if err := e.pool.QueryRow(context.Background(), `
			SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database()
			  AND wait_event_type = 'Lock'
			  AND cardinality(pg_blocking_pids(pid)) > 0
			  AND query LIKE $1`, stmtLike).Scan(&n); err != nil {
			t.Fatalf("pg_stat_activity: %v", err)
		}
		if n > 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no transaction was observed waiting on a lock while running %q", stmtLike)
}

// Statements of the order repository: the row lock read
// (GetByIDForUpdate) and the versioned transition write (Update).
const (
	orderLockStmt   = "%FROM ordering.orders%FOR UPDATE%"
	orderUpdateStmt = "%UPDATE ordering.orders%"
)

func assertStillWaiting[T any](t *testing.T, ch <-chan T, what string) {
	t.Helper()
	select {
	case v := <-ch:
		t.Fatalf("%s returned while the order row was locked: %v", what, v)
	default:
	}
}

// pausingItemRepo pauses AddOrderItem after its item insert, before the
// transaction commits, so the insert is made under the order row lock and is
// not yet visible to anyone else.
type pausingItemRepo struct {
	orderitem.OrderItemRepository
	p *pausePoint
}

func (r pausingItemRepo) Create(ctx context.Context, i *orderitem.OrderItem) error {
	if err := r.OrderItemRepository.Create(ctx, i); err != nil {
		return err
	}
	r.p.hit()
	return nil
}

// routedOrder is an order of a brand enrolled in product routing whose first
// product has an API route.
type routedOrder struct {
	tenant  string
	o       *order.Order
	product string
	routes  fulfilmentroute.Repository
}

// newRoutedOrder creates an enrolled brand's order with one API-routed
// product and drives it through the real order transitions to upTo
// (CONFIRMED or PROVISIONING).
func newRoutedOrder(t *testing.T, e env, upTo string) routedOrder {
	t.Helper()
	ctx := context.Background()
	tenant := uuid()
	o := newOrder(t, e, tenant)
	product := uuid()
	if _, err := e.ordUC.AddOrderItem(ctx, tenant, "", o.OrderID, product, "", "CAT-IT", "USD", "c", "t", 1, 100); err != nil {
		t.Fatalf("add item: %v", err)
	}
	steps := []func(context.Context, string, string) error{e.ordUC.ValidateOrder, e.ordUC.ConfirmOrder}
	if upTo == order.StatusProvisioning {
		steps = append(steps, e.ordUC.StartProvisioning)
	}
	for _, step := range steps {
		if err := step(ctx, tenant, o.OrderID); err != nil {
			t.Fatalf("drive order to %s: %v", upTo, err)
		}
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO ordering.fulfilment_routing_enrolments (tenant_id, brand_id) VALUES ($1, $2)`, tenant, o.BrandID); err != nil {
		t.Fatalf("enrol: %v", err)
	}
	registerRoute(t, e, tenant, o.BrandID, product, "API", "SYNTH_API", "")
	r := routedOrder{tenant: tenant, o: o, product: product, routes: pgstore.NewFulfilmentRouteRepository(e.pool)}
	if s := r.status(t, e); s != upTo {
		t.Fatalf("order = %s, want %s", s, upTo)
	}
	return r
}

// fulfil creates the product's routed provisioning record and starts it
// against an adapter that reports it in service, so it is ACTIVATED. The
// order must be PROVISIONING.
func (r routedOrder) fulfil(t *testing.T, e env, product string) {
	t.Helper()
	ctx := context.Background()
	tasks := pgstore.NewManualTaskRepository(e.pool)
	outbox := pgstore.NewOutboxRepository(e.pool)
	store := ucmanual.Store{Tasks: tasks, Outbox: outbox}
	provs := ucprov.WithProductRouting(
		ucprov.WithSellability(ucprov.NewProvisioningUsecaseWithManualFulfilment(store, pgstore.NewProvisioningRepository(e.pool), pgstore.NewSIMRepository(e.pool), outbox, pgstore.NewTxManager(e.pool), e.orders), allowSellable{}),
		ucprov.ProductRouting{Policies: r.routes, Items: e.items, API: &completingGateway{}})
	p, err := provs.CreateProvisioningRecordWithRoute(ctx, "", "", "", r.o.OrderID, r.tenant, r.o.BrandID,
		r.o.CustomerID, r.o.AccountID, "", product, "", "SYNTHETIC", "US", "it-corr", "it-trace")
	if err != nil {
		t.Fatalf("create provisioning for %s: %v", product, err)
	}
	if err := provs.StartProvisioning(ctx, r.tenant, p.ProvisioningID); err != nil {
		t.Fatalf("start provisioning for %s: %v", product, err)
	}
}

// gatedOrdersWith is the production wiring of the order usecase (manual
// queue and activation check). policies and gateItems feed the check;
// itemRepo is the repository AddOrderItem writes through.
func gatedOrdersWith(e env, policies fulfilmentroute.Repository, gateItems fulfilmentgate.ItemLister, itemRepo orderitem.OrderItemRepository) ucorder.OrderUsecase {
	tasks := pgstore.NewManualTaskRepository(e.pool)
	outbox := pgstore.NewOutboxRepository(e.pool)
	gate := &fulfilmentgate.Gate{Policies: policies, Items: gateItems, Records: pgstore.NewProvisioningOrderLister(e.pool), Tasks: tasks}
	return ucorder.WithFulfilmentGate(
		ucorder.WithSellability(ucorder.NewOrderUsecaseWithManualTasks(ucmanual.Store{Tasks: tasks, Outbox: outbox}, e.orders, itemRepo, outbox,
			pgstore.NewTxManager(e.pool), allowCustomerAccountOwnership{}), allowSellable{}), gate)
}

func gatedOrders(e env, policies fulfilmentroute.Repository, gateItems fulfilmentgate.ItemLister) ucorder.OrderUsecase {
	return gatedOrdersWith(e, policies, gateItems, e.items)
}

func (r routedOrder) status(t *testing.T, e env) string {
	t.Helper()
	got, err := e.orders.GetByID(context.Background(), r.tenant, r.o.OrderID)
	if err != nil || got == nil {
		t.Fatalf("read order: %v", err)
	}
	return got.Status
}

func (r routedOrder) itemCount(t *testing.T, e env) int {
	t.Helper()
	items, err := e.items.ListByOrder(context.Background(), r.tenant, r.o.OrderID)
	if err != nil {
		t.Fatalf("list items: %v", err)
	}
	return len(items)
}

func (r routedOrder) addItem(uc ucorder.OrderUsecase, product string) error {
	_, err := uc.AddOrderItem(context.Background(), r.tenant, "", r.o.OrderID, product, "", "CAT-IT", "USD", "c", "t", 1, 100)
	return err
}

// Sequence 1, activation wins. The enrolled brand's order is PROVISIONING
// with its product fulfilled. ActivateOrder takes the order lock and is
// paused inside the activation check; AddOrderItem is then observed waiting
// on that lock; activation commits; AddOrderItem resumes, reads the order as
// ACTIVE and refuses with ErrOrderItemsClosed; no item is inserted.
func TestIntegrationActivationFirstBlocksOrderItemAddition(t *testing.T) {
	e := setup(t)
	r := newRoutedOrder(t, e, order.StatusProvisioning)
	r.fulfil(t, e, r.product)
	pause := newPausePoint()
	activator := gatedOrders(e, r.routes, pausingItems{ItemLister: e.items, p: pause})
	adder := gatedOrders(e, r.routes, e.items)

	activated := make(chan error, 1)
	go func() { activated <- activator.ActivateOrder(context.Background(), r.tenant, r.o.OrderID) }()
	awaitClosed(t, pause.reached, "activation to hold the order lock")

	added := make(chan error, 1)
	go func() { added <- r.addItem(adder, uuid()) }()
	waitForLockWaiter(t, e, orderLockStmt)
	assertStillWaiting(t, added, "AddOrderItem")

	close(pause.release)
	if err := await(t, activated, "activation"); err != nil {
		t.Fatalf("activation: %v", err)
	}
	err := await(t, added, "item addition")
	if !errors.Is(err, fulfilmentgate.ErrOrderItemsClosed) {
		t.Fatalf("item addition after activation: %v, want ErrOrderItemsClosed", err)
	}
	// The refusal reports the status AddOrderItem read under the lock: the
	// committed ACTIVE, not the PROVISIONING it would have read without
	// waiting.
	if !strings.Contains(err.Error(), "is "+order.StatusActive) {
		t.Fatalf("item addition did not see the order as ACTIVE: %v", err)
	}
	if s := r.status(t, e); s != order.StatusActive {
		t.Fatalf("order = %s, want ACTIVE", s)
	}
	if n := r.itemCount(t, e); n != 1 {
		t.Fatalf("order has %d items, want 1: the refused item was written", n)
	}
}

// Sequence 2, item addition wins. The enrolled brand's order is CONFIRMED.
// AddOrderItem (the real path) takes the order lock, inserts a new product and
// is paused before commit. The real START_PROVISIONING transition is then
// observed waiting on the order row; the item commits; the transition
// completes to PROVISIONING. With the original product fulfilled, ActivateOrder
// sees the new product and refuses with ErrFulfilmentIncomplete naming it, and
// the order stays PROVISIONING.
func TestIntegrationOrderItemAdditionFirstBlocksActivation(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	r := newRoutedOrder(t, e, order.StatusConfirmed)
	newProduct := uuid()
	// The new product is classified, so what blocks activation is its missing
	// fulfilment, not a missing route.
	registerRoute(t, e, r.tenant, r.o.BrandID, newProduct, "API", "SYNTH_API", "")

	pause := newPausePoint()
	adder := gatedOrdersWith(e, r.routes, e.items, pausingItemRepo{OrderItemRepository: e.items, p: pause})
	orders := gatedOrders(e, r.routes, e.items)

	added := make(chan error, 1)
	go func() { added <- r.addItem(adder, newProduct) }()
	select {
	case <-pause.reached:
	case err := <-added:
		t.Fatalf("AddOrderItem on a CONFIRMED order ended before inserting: %v", err)
	case <-time.After(lockTestTimeout):
		t.Fatal("timed out waiting for AddOrderItem to insert under the order lock")
	}
	// The insert is made but not committed.
	if n := r.itemCount(t, e); n != 1 {
		t.Fatalf("uncommitted item is visible: %d items", n)
	}

	started := make(chan error, 1)
	go func() { started <- orders.StartProvisioning(ctx, r.tenant, r.o.OrderID) }()
	waitForLockWaiter(t, e, orderUpdateStmt)
	assertStillWaiting(t, started, "StartProvisioning")
	if s := r.status(t, e); s != order.StatusConfirmed {
		t.Fatalf("order = %s while the item transaction holds the lock, want CONFIRMED", s)
	}

	close(pause.release)
	if err := await(t, added, "item addition"); err != nil {
		t.Fatalf("item addition on a CONFIRMED order: %v", err)
	}
	if err := await(t, started, "START_PROVISIONING"); err != nil {
		t.Fatalf("START_PROVISIONING after the item commit: %v", err)
	}
	if s := r.status(t, e); s != order.StatusProvisioning {
		t.Fatalf("order = %s, want PROVISIONING", s)
	}
	if n := r.itemCount(t, e); n != 2 {
		t.Fatalf("order has %d items, want 2", n)
	}

	r.fulfil(t, e, r.product)
	err := orders.ActivateOrder(ctx, r.tenant, r.o.OrderID)
	if !errors.Is(err, fulfilmentgate.ErrFulfilmentIncomplete) || !strings.Contains(err.Error(), newProduct) {
		t.Fatalf("activation: %v, want ErrFulfilmentIncomplete naming the new product %s", err, newProduct)
	}
	if s := r.status(t, e); s != order.StatusProvisioning {
		t.Fatalf("order = %s after the refused activation, want PROVISIONING", s)
	}
}

// A refused AddOrderItem releases the order lock on rollback. AddOrderItem
// takes the lock on an enrolled brand's PROVISIONING order and is paused in
// its enrolment check; ActivateOrder is observed waiting; on release the item
// is refused, and activation proceeds against the unchanged product set.
func TestIntegrationRefusedOrderItemAdditionReleasesTheLock(t *testing.T) {
	e := setup(t)
	r := newRoutedOrder(t, e, order.StatusProvisioning)
	r.fulfil(t, e, r.product)
	pause := newPausePoint()
	adder := gatedOrders(e, pausingPolicies{Repository: r.routes, p: pause}, e.items)
	activator := gatedOrders(e, r.routes, e.items)

	added := make(chan error, 1)
	go func() { added <- r.addItem(adder, uuid()) }()
	awaitClosed(t, pause.reached, "item addition to hold the order lock")

	activated := make(chan error, 1)
	go func() { activated <- activator.ActivateOrder(context.Background(), r.tenant, r.o.OrderID) }()
	waitForLockWaiter(t, e, orderLockStmt)
	assertStillWaiting(t, activated, "ActivateOrder")

	close(pause.release)
	if err := await(t, added, "item addition"); !errors.Is(err, fulfilmentgate.ErrOrderItemsClosed) {
		t.Fatalf("item addition on a PROVISIONING order: %v, want ErrOrderItemsClosed", err)
	}
	if err := await(t, activated, "activation"); err != nil {
		t.Fatalf("activation after the refused addition: %v", err)
	}
	if s := r.status(t, e); s != order.StatusActive {
		t.Fatalf("order = %s, want ACTIVE", s)
	}
	if n := r.itemCount(t, e); n != 1 {
		t.Fatalf("order has %d items, want 1", n)
	}
}

// The status rule against PostgreSQL: an enrolled brand's order accepts items
// up to CONFIRMED and refuses them from PROVISIONING; a brand that is not
// enrolled is unaffected.
func TestIntegrationOrderItemAdditionStatusRule(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	routes := pgstore.NewFulfilmentRouteRepository(e.pool)
	uc := gatedOrders(e, routes, e.items)
	add := func(tenant, orderID string) error {
		_, err := uc.AddOrderItem(ctx, tenant, "", orderID, uuid(), "", "CAT-IT", "USD", "c", "t", 1, 100)
		return err
	}

	for _, enrolled := range []bool{true, false} {
		tenant := uuid()
		o := newOrder(t, e, tenant)
		if enrolled {
			if _, err := e.pool.Exec(ctx, `INSERT INTO ordering.fulfilment_routing_enrolments (tenant_id, brand_id) VALUES ($1, $2)`, tenant, o.BrandID); err != nil {
				t.Fatalf("enrol: %v", err)
			}
		}
		steps := []struct {
			status string
			next   func(context.Context, string, string) error
		}{
			{order.StatusPending, e.ordUC.ValidateOrder},
			{order.StatusValidating, e.ordUC.ConfirmOrder},
			{order.StatusConfirmed, e.ordUC.StartProvisioning},
			{order.StatusProvisioning, nil},
		}
		for _, s := range steps {
			err := add(tenant, o.OrderID)
			switch {
			case !enrolled && err != nil:
				t.Fatalf("not enrolled, %s: %v", s.status, err)
			case enrolled && s.status == order.StatusProvisioning && !errors.Is(err, fulfilmentgate.ErrOrderItemsClosed):
				t.Fatalf("enrolled, PROVISIONING: %v, want ErrOrderItemsClosed", err)
			case enrolled && s.status != order.StatusProvisioning && err != nil:
				t.Fatalf("enrolled, %s: %v", s.status, err)
			}
			if s.next != nil {
				if err := s.next(ctx, tenant, o.OrderID); err != nil {
					t.Fatalf("advance from %s: %v", s.status, err)
				}
			}
		}
		items, err := e.items.ListByOrder(ctx, tenant, o.OrderID)
		if err != nil {
			t.Fatalf("list items: %v", err)
		}
		want := 3
		if !enrolled {
			want = 4
		}
		if len(items) != want {
			t.Fatalf("enrolled=%v: %d items, want %d", enrolled, len(items), want)
		}
	}
}
