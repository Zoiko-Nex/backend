package manualtask_test

// Product-level fulfilment routing (issue #70), exercised through the real
// provisioning, order and manual queue usecases over the in-memory ordering
// store. Every tenant, brand, product and supplier value here is synthetic.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"zoikonex/order-management-provisioning/internal/domain/fulfilmentroute"
	domain "zoikonex/order-management-provisioning/internal/domain/manualtask"
	"zoikonex/order-management-provisioning/internal/domain/order"
	"zoikonex/order-management-provisioning/internal/domain/orderitem"
	"zoikonex/order-management-provisioning/internal/domain/provisioning"
	"zoikonex/order-management-provisioning/internal/usecase/fulfilmentgate"
	"zoikonex/order-management-provisioning/internal/usecase/manualtask"
	ucorder "zoikonex/order-management-provisioning/internal/usecase/order"
	ucprov "zoikonex/order-management-provisioning/internal/usecase/provisioning"
)

const (
	productAPI          = "a0000000-0000-4000-8000-0000000000a1"
	productManual       = "a0000000-0000-4000-8000-0000000000a2"
	productUnclassified = "a0000000-0000-4000-8000-0000000000a3"
	orderBrandY         = "44444444-4444-4444-8444-4444444444b1"
	orderTenantB        = "44444444-4444-4444-8444-4444444444c1"
	supplierManual      = "SYNTH_OPS"
	supplierAPI         = "SYNTH_API"
	routingCorrelation  = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
)

// ─── Fakes ───────────────────────────────────────────────────────────────────

type memRoutes struct {
	mu       sync.Mutex
	enrolled map[string]bool // tenant|brand
	policies []fulfilmentroute.Policy
	err      error
}

func (m *memRoutes) enrol(tenant, brand string) { m.enrolled[tenant+"|"+brand] = true }

func (m *memRoutes) register(p fulfilmentroute.Policy) {
	if p.Status == "" {
		p.Status = fulfilmentroute.StatusActive
	}
	p.PolicyID = fmt.Sprintf("f0000000-0000-4000-8000-%012d", len(m.policies)+1)
	p.Version = 1
	m.policies = append(m.policies, p)
}

func (m *memRoutes) IsEnrolled(_ context.Context, tenantID, brandID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return false, m.err
	}
	return m.enrolled[tenantID+"|"+brandID], nil
}

func (m *memRoutes) GetActive(_ context.Context, tenantID, brandID, productID string) (*fulfilmentroute.Policy, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return nil, m.err
	}
	for _, p := range m.policies {
		if p.TenantID == tenantID && p.BrandID == brandID && p.ProductID == productID && p.Status == fulfilmentroute.StatusActive {
			cp := p
			return &cp, nil
		}
	}
	return nil, nil
}

type memItems struct{ items []*orderitem.OrderItem }

func (m *memItems) add(tenant, orderID, product string) {
	m.items = append(m.items, &orderitem.OrderItem{OrderItemID: fmt.Sprintf("item-%d", len(m.items)+1), TenantID: tenant, OrderID: orderID, ProductID: product})
}

func (m *memItems) ListByOrder(_ context.Context, tenantID, orderID string) ([]*orderitem.OrderItem, error) {
	var out []*orderitem.OrderItem
	for _, it := range m.items {
		if it.TenantID == tenantID && it.OrderID == orderID {
			out = append(out, it)
		}
	}
	return out, nil
}

// fakeGateway stands in for an APIFulfilmentClient. No implementation exists
// in production; this proves how the usecase treats one.
type fakeGateway struct {
	calls []ucprov.APIFulfilmentRequest
	res   *ucprov.APIFulfilmentResult
	err   error
}

func (g *fakeGateway) Fulfil(_ context.Context, req ucprov.APIFulfilmentRequest) (*ucprov.APIFulfilmentResult, error) {
	g.calls = append(g.calls, req)
	return g.res, g.err
}

// uniqueProvs applies uq_provisioning_routed_order_product (migration 000006):
// a policy-routed product has at most one non-FAILED record per order.
type uniqueProvs struct{ memProvs }

func (r uniqueProvs) Create(ctx context.Context, p *provisioning.ProvisioningRecord) error {
	if p.RoutingPolicyID != "" {
		r.db.mu.Lock()
		for _, x := range r.db.provs {
			if x.RoutingPolicyID != "" && x.TenantID == p.TenantID && x.OrderID == p.OrderID &&
				x.ProductID == p.ProductID && x.Status != provisioning.StatusFailed {
				r.db.mu.Unlock()
				return provisioning.ErrDuplicateProvisioning
			}
		}
		r.db.mu.Unlock()
	}
	return r.memProvs.Create(ctx, p)
}

// ─── Rig ─────────────────────────────────────────────────────────────────────

type routingRig struct {
	db      *memDB
	ledger  *fakeLedger
	queue   manualtask.Usecase
	orders  ucorder.OrderUsecase
	provs   ucprov.ProvisioningUsecase
	routes  *memRoutes
	items   *memItems
	gateway *fakeGateway
}

type rigOption func(*ucprov.ProductRouting)

func withGateway(g *fakeGateway) rigOption {
	return func(r *ucprov.ProductRouting) { r.API = g }
}

// newRoutingRig enrols tenantA/brandX and registers synthetic routes:
// productAPI → API, productManual → MANUAL (SYNTH_OPS, MOBILE_ACTIVATION).
// productUnclassified has none. brandY of tenantA is not enrolled.
func newRoutingRig(t *testing.T, opts ...rigOption) *routingRig {
	t.Helper()
	db := newMemDB()
	ledger := newFakeLedger()
	store := manualtask.Store{Tasks: memTasks{db}, Outbox: memOutbox{db}}
	routes, items := &memRoutes{enrolled: map[string]bool{}}, &memItems{}
	gate := &fulfilmentgate.Gate{Policies: routes, Items: items, Records: memOrderRecords{db}, Tasks: memTasks{db}}
	r := &routingRig{
		db: db, ledger: ledger, routes: routes, items: items,
		queue: manualtask.New(manualtask.Deps{
			Tasks: memTasks{db}, Orders: memOrders{db}, Provisioning: memProvs{db},
			Outbox: memOutbox{db}, Tx: memTx{db}, Evidence: ledger,
			Now:  func() time.Time { return time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC) },
			Gate: gate,
		}),
		orders: ucorder.WithFulfilmentGate(
			ucorder.WithSellability(ucorder.NewOrderUsecaseWithManualTasks(store, memOrders{db}, nil, memOutbox{db}, memTx{db}), allowSellable{}), gate),
	}
	cfg := ucprov.ProductRouting{Policies: r.routes, Items: r.items}
	for _, o := range opts {
		o(&cfg)
	}
	if g, ok := cfg.API.(*fakeGateway); ok {
		r.gateway = g
	}
	r.provs = ucprov.WithProductRouting(
		ucprov.WithSellability(ucprov.NewProvisioningUsecaseWithManualFulfilment(store, uniqueProvs{memProvs{db}}, nil, memOutbox{db}, memTx{db}, memOrders{db}), allowSellable{}),
		cfg)

	r.routes.enrol(tenantA, brandX)
	r.routes.register(fulfilmentroute.Policy{TenantID: tenantA, BrandID: brandX, ProductID: productAPI,
		FulfilmentRoute: provisioning.RouteAPI, SupplierCode: supplierAPI})
	r.routes.register(fulfilmentroute.Policy{TenantID: tenantA, BrandID: brandX, ProductID: productManual,
		FulfilmentRoute: provisioning.RouteManual, SupplierCode: supplierManual, ManualTaskType: domain.TypeMobileActivation})

	r.addOrder(orderID, tenantA, brandX, productAPI, productManual, productUnclassified)
	r.addOrder(orderBrandY, tenantA, brandY, productAPI, productManual)
	r.addOrder(orderTenantB, tenantB, brandX, productAPI, productManual)
	return r
}

func (r *routingRig) addOrder(id, tenant, brand string, products ...string) {
	r.db.orders[id] = order.Order{
		OrderID: id, TenantID: tenant, BrandID: brand, CustomerID: customerID, AccountID: accountID,
		OrderType: order.TypeNewService, Status: order.StatusProvisioning, CatalogVersionID: "cv-synthetic",
		CurrencyCode: "GBP", CountryCode: "GB", DataResidencyRegion: "eu-west-2", Version: 4,
		CorrelationID: routingCorrelation,
	}
	for _, p := range products {
		r.items.add(tenant, id, p)
	}
}

func (r *routingRig) create(tenant, callerBrand, orderID, product, route, supplier string) (*provisioning.ProvisioningRecord, error) {
	return r.provs.CreateProvisioningRecordWithRoute(actorCtx("sales-agent"), route, supplier,
		"", orderID, tenant, callerBrand, customerID, accountID, "", product, "", "SYNTHETIC", "GB",
		routingCorrelation, "trace-routing")
}

func (r *routingRig) counts() (provs, tasks, outbox int) {
	r.db.mu.Lock()
	defer r.db.mu.Unlock()
	return len(r.db.provs), len(r.db.tasks), len(r.db.outbox)
}

func (r *routingRig) prov(id string) provisioning.ProvisioningRecord {
	r.db.mu.Lock()
	defer r.db.mu.Unlock()
	return r.db.provs[id]
}

// ─── Classification ──────────────────────────────────────────────────────────

func TestAPIProductIsRoutedToAPIByPolicy(t *testing.T) {
	r := newRoutingRig(t)
	p, err := r.create(tenantA, brandX, orderID, productAPI, "", "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if p.FulfilmentRoute != provisioning.RouteAPI || p.SupplierCode != supplierAPI || p.RoutingPolicyID != r.routes.policies[0].PolicyID {
		t.Fatalf("record route=%q supplier=%q policy=%q", p.FulfilmentRoute, p.SupplierCode, p.RoutingPolicyID)
	}
	stored := r.prov(p.ProvisioningID)
	if stored.RoutingPolicyID == "" || stored.BrandID != brandX || stored.Status != provisioning.StatusPending {
		t.Fatalf("stored = %+v", stored)
	}
	if _, tasks, _ := r.counts(); tasks != 0 {
		t.Fatalf("API classification opened %d manual tasks", tasks)
	}
}

func TestManualProductIsRoutedToTheManualQueueByPolicy(t *testing.T) {
	r := newRoutingRig(t)
	p, err := r.create(tenantA, brandX, orderID, productManual, "", "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if p.FulfilmentRoute != provisioning.RouteManual || p.SupplierCode != supplierManual || p.RoutingPolicyID != r.routes.policies[1].PolicyID {
		t.Fatalf("record route=%q supplier=%q policy=%q", p.FulfilmentRoute, p.SupplierCode, p.RoutingPolicyID)
	}
}

// A tenant-level caller (no brand, or identity-tenancy's zero brand) is routed
// by the order's brand, and the record carries the order's brand.
func TestTenantLevelCallerIsRoutedByTheOrdersBrand(t *testing.T) {
	for _, caller := range []string{"", zeroBrand} {
		r := newRoutingRig(t)
		p, err := r.create(tenantA, caller, orderID, productManual, "", "")
		if err != nil {
			t.Fatalf("caller brand %q: %v", caller, err)
		}
		if p.FulfilmentRoute != provisioning.RouteManual || p.BrandID != brandX || p.RoutingPolicyID == "" {
			t.Fatalf("caller brand %q: route=%q brand=%q policy=%q", caller, p.FulfilmentRoute, p.BrandID, p.RoutingPolicyID)
		}
		if _, err := r.create(tenantA, caller, orderID, productUnclassified, provisioning.RouteAPI, ""); !errors.Is(err, fulfilmentroute.ErrProductNotClassified) {
			t.Fatalf("caller brand %q escaped the policy: %v", caller, err)
		}
	}
}

// ─── Fail closed ─────────────────────────────────────────────────────────────

func TestUnclassifiedProductFailsClosed(t *testing.T) {
	r := newRoutingRig(t)
	cases := []struct {
		name, product, route, supplier string
		want                           error
	}{
		{"unclassified, no route", productUnclassified, "", "", fulfilmentroute.ErrProductNotClassified},
		{"unclassified, caller says API", productUnclassified, provisioning.RouteAPI, "", fulfilmentroute.ErrProductNotClassified},
		{"unclassified, caller says MANUAL", productUnclassified, provisioning.RouteManual, supplierManual, fulfilmentroute.ErrProductNotClassified},
		{"no product", "", "", "", fulfilmentroute.ErrProductRequired},
		{"product not on the order", "a0000000-0000-4000-8000-0000000000ff", "", "", fulfilmentroute.ErrProductNotOnOrder},
	}
	for _, c := range cases {
		if _, err := r.create(tenantA, brandX, orderID, c.product, c.route, c.supplier); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
		}
	}
	if provs, tasks, outbox := r.counts(); provs+tasks+outbox != 0 {
		t.Fatalf("refused requests wrote provs=%d tasks=%d outbox=%d", provs, tasks, outbox)
	}

	// A retired route is not a classification.
	r.routes.policies[0].Status = fulfilmentroute.StatusRetired
	if _, err := r.create(tenantA, brandX, orderID, productAPI, "", ""); !errors.Is(err, fulfilmentroute.ErrProductNotClassified) {
		t.Fatalf("retired route: err = %v", err)
	}
}

func TestRoutingFailsClosedWhenItCannotDecide(t *testing.T) {
	// Policy store failing.
	r := newRoutingRig(t)
	r.routes.err = errors.New("db down")
	if _, err := r.create(tenantA, brandX, orderID, productAPI, "", ""); !errors.Is(err, fulfilmentroute.ErrRoutingUnavailable) {
		t.Fatalf("policy store down: %v", err)
	}

	// Routing attached without a policy store: refuse every brand.
	db := newMemDB()
	store := manualtask.Store{Tasks: memTasks{db}, Outbox: memOutbox{db}}
	provs := ucprov.WithProductRouting(
		ucprov.WithSellability(ucprov.NewProvisioningUsecaseWithManualFulfilment(store, memProvs{db}, nil, memOutbox{db}, memTx{db}, memOrders{db}), allowSellable{}),
		ucprov.ProductRouting{})
	db.orders[orderBrandY] = order.Order{OrderID: orderBrandY, TenantID: tenantA, BrandID: brandY, CustomerID: customerID, AccountID: accountID, Status: order.StatusProvisioning}
	if _, err := provs.CreateProvisioningRecordWithRoute(actorCtx("x"), "", "", "", orderBrandY, tenantA, brandY,
		customerID, accountID, "", productAPI, "", "SYNTHETIC", "GB", routingCorrelation, "t"); !errors.Is(err, fulfilmentroute.ErrRoutingUnavailable) {
		t.Fatalf("no policy store: %v", err)
	}

	// Enrolled brand without an order item lookup.
	r2 := newRoutingRig(t, func(c *ucprov.ProductRouting) { c.Items = nil })
	if _, err := r2.create(tenantA, brandX, orderID, productAPI, "", ""); !errors.Is(err, fulfilmentroute.ErrRoutingUnavailable) {
		t.Fatalf("no item lookup: %v", err)
	}
	if provs, _, _ := r2.counts(); provs != 0 {
		t.Fatal("a refused request wrote a record")
	}
}

// The manual queue supports MOBILE_ACTIVATION only. A route naming another
// task type (as a broadband product would need) is refused as misconfigured
// rather than opening the wrong kind of task.
func TestManualRouteWithAnUnsupportedTaskTypeIsRefused(t *testing.T) {
	r := newRoutingRig(t)
	r.routes.policies[1].ManualTaskType = "SYNTHETIC_INSTALLATION"
	if _, err := r.create(tenantA, brandX, orderID, productManual, "", ""); !errors.Is(err, fulfilmentroute.ErrInvalidPolicy) {
		t.Fatalf("err = %v, want ErrInvalidPolicy", err)
	}
	if provs, tasks, _ := r.counts(); provs+tasks != 0 {
		t.Fatal("a misconfigured route wrote state")
	}
}

// ─── Isolation ───────────────────────────────────────────────────────────────

func TestAnotherTenantOrBrandCannotUseAProductsPolicy(t *testing.T) {
	r := newRoutingRig(t)

	// Tenant B enrols the same brand id. Tenant A's routes are not visible to
	// it, so the same product is unclassified there.
	r.routes.enrol(tenantB, brandX)
	if _, err := r.create(tenantB, brandX, orderTenantB, productManual, "", ""); !errors.Is(err, fulfilmentroute.ErrProductNotClassified) {
		t.Fatalf("tenant B used tenant A's route: %v", err)
	}

	// Brand Y of tenant A enrols. Brand X's routes do not apply to it.
	r.routes.enrol(tenantA, brandY)
	if _, err := r.create(tenantA, brandY, orderBrandY, productManual, "", ""); !errors.Is(err, fulfilmentroute.ErrProductNotClassified) {
		t.Fatalf("brand Y used brand X's route: %v", err)
	}

	// A brand Y caller cannot provision brand X's order (and so cannot borrow
	// its routes); it is reported as not found.
	if _, err := r.create(tenantA, brandY, orderID, productManual, "", ""); !errors.Is(err, ucprov.ErrOrderNotFound) {
		t.Fatalf("brand Y caller on brand X order: %v", err)
	}
	// Nor can a tenant B caller reach tenant A's order.
	if _, err := r.create(tenantB, brandX, orderID, productManual, "", ""); !errors.Is(err, ucprov.ErrOrderNotFound) {
		t.Fatalf("tenant B caller on tenant A order: %v", err)
	}
	if provs, tasks, outbox := r.counts(); provs+tasks+outbox != 0 {
		t.Fatalf("refused requests wrote provs=%d tasks=%d outbox=%d", provs, tasks, outbox)
	}
}

// A caller of an enrolled brand cannot escape the policy by provisioning an
// order of a brand that is not enrolled.
func TestEnrolledBrandCallerCannotUseAnotherBrandsOrder(t *testing.T) {
	r := newRoutingRig(t)
	if _, err := r.create(tenantA, brandX, orderBrandY, productManual, provisioning.RouteAPI, ""); !errors.Is(err, ucprov.ErrOrderNotFound) {
		t.Fatalf("err = %v, want ErrOrderNotFound", err)
	}
}

// ─── Caller-supplied routing ─────────────────────────────────────────────────

func TestConflictingCallerRoutingIsRejected(t *testing.T) {
	r := newRoutingRig(t)
	conflicts := []struct{ name, product, route, supplier string }{
		{"API over MANUAL", productManual, provisioning.RouteAPI, ""},
		{"MANUAL over API", productAPI, provisioning.RouteManual, supplierManual},
		{"other supplier", productManual, provisioning.RouteManual, "SYNTH_OTHER"},
		{"supplier only", productManual, "", "SYNTH_OTHER"},
		{"API supplier differs", productAPI, "", "SYNTH_OTHER"},
		{"lower-case route", productManual, "manual", ""},
	}
	for _, c := range conflicts {
		if _, err := r.create(tenantA, brandX, orderID, c.product, c.route, c.supplier); !errors.Is(err, fulfilmentroute.ErrRoutingConflict) {
			t.Errorf("%s: err = %v, want ErrRoutingConflict", c.name, err)
		}
	}
	if provs, tasks, outbox := r.counts(); provs+tasks+outbox != 0 {
		t.Fatalf("conflicting requests wrote provs=%d tasks=%d outbox=%d", provs, tasks, outbox)
	}
	// Repeating the registered values is accepted.
	p, err := r.create(tenantA, brandX, orderID, productManual, provisioning.RouteManual, supplierManual)
	if err != nil || p.FulfilmentRoute != provisioning.RouteManual || p.SupplierCode != supplierManual {
		t.Fatalf("matching values: %v %+v", err, p)
	}
}

// ─── Manual fulfilment through the #68 queue ─────────────────────────────────

func TestManualRoutingOpensTheTaskAndCompletesThroughTheQueue(t *testing.T) {
	r := newRoutingRig(t)
	p, err := r.create(tenantA, brandX, orderID, productManual, "", "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := r.provs.StartProvisioning(actorCtx("sales-agent"), tenantA, p.ProvisioningID); err != nil {
		t.Fatalf("start: %v", err)
	}
	tasks, _ := memTasks{r.db}.ListByOrder(context.Background(), tenantA, orderID)
	if len(tasks) != 1 {
		t.Fatalf("start opened %d tasks, want 1", len(tasks))
	}
	task := tasks[0]
	if task.SupplierCode != supplierManual || task.TaskType != domain.TypeMobileActivation || task.Status != domain.StatusOpen ||
		task.ProvisioningID != p.ProvisioningID || task.BrandID != brandX || task.TenantID != tenantA {
		t.Fatalf("task = %+v", task)
	}
	// The generic activation cannot bypass the queue.
	if err := r.provs.ActivateProvisioning(actorCtx("api"), tenantA, p.ProvisioningID, "REF", ""); !errors.Is(err, domain.ErrManualFulfilmentRequired) {
		t.Fatalf("generic activate: %v", err)
	}
	// A second start writes nothing.
	_, tasksBefore, _ := r.counts()
	if err := r.provs.StartProvisioning(actorCtx("x"), tenantA, p.ProvisioningID); err == nil {
		t.Fatal("second start succeeded")
	}
	if _, tasksAfter, _ := r.counts(); tasksAfter != tasksBefore {
		t.Fatal("second start opened another task")
	}

	// Another brand's operator cannot see or claim it.
	if _, err := r.queue.Claim(context.Background(), manualtask.Scope{TenantID: tenantA, BrandID: brandY}, task.TaskID, operator); !errors.Is(err, manualtask.ErrTaskNotFound) {
		t.Fatalf("brand Y claim: %v", err)
	}
	if _, err := r.queue.Claim(context.Background(), scopeX, task.TaskID, operator); err != nil {
		t.Fatalf("claim: %v", err)
	}
	done, err := r.queue.Complete(context.Background(), scopeX, task.TaskID, operator,
		manualtask.CompleteInput{ProviderReference: "SYNTH-REF-1", NetworkIdentity: "000000000001"})
	if err != nil || done.Status != domain.StatusCompleted {
		t.Fatalf("complete: %v", err)
	}
	stored := r.prov(p.ProvisioningID)
	if stored.Status != provisioning.StatusActivated || stored.ProviderRef != "SYNTH-REF-1" || stored.EvidenceID == "" {
		t.Fatalf("provisioning after completion = %+v", stored)
	}
	if len(r.ledger.calls) != 1 {
		t.Fatalf("evidence appends = %d, want 1", len(r.ledger.calls))
	}
	// The order also carries an API product and an unclassified product, so
	// completing this one task does not activate it (issue #70 order gate).
	r.db.mu.Lock()
	ordStatus := r.db.orders[orderID].Status
	r.db.mu.Unlock()
	if ordStatus != order.StatusProvisioning {
		t.Fatalf("order = %s, want PROVISIONING while other products are outstanding", ordStatus)
	}
}

// ─── Duplicates ──────────────────────────────────────────────────────────────

func TestDuplicateRoutedProvisioningIsRefused(t *testing.T) {
	r := newRoutingRig(t)
	first, err := r.create(tenantA, brandX, orderID, productManual, "", "")
	if err != nil {
		t.Fatalf("first: %v", err)
	}
	_, _, outboxBefore := r.counts()
	if _, err := r.create(tenantA, brandX, orderID, productManual, "", ""); !errors.Is(err, provisioning.ErrDuplicateProvisioning) {
		t.Fatalf("second create: %v", err)
	}
	if provs, _, outbox := r.counts(); provs != 1 || outbox != outboxBefore {
		t.Fatalf("duplicate wrote provs=%d outbox=%d->%d", provs, outboxBefore, outbox)
	}
	// Another product of the same order is a separate record.
	if _, err := r.create(tenantA, brandX, orderID, productAPI, "", ""); err != nil {
		t.Fatalf("other product: %v", err)
	}
	// After the first record fails, the product can be provisioned again.
	if err := r.provs.FailProvisioning(actorCtx("x"), tenantA, first.ProvisioningID, "synthetic failure"); err != nil {
		t.Fatalf("fail: %v", err)
	}
	if _, err := r.create(tenantA, brandX, orderID, productManual, "", ""); err != nil {
		t.Fatalf("retry after failure: %v", err)
	}
}

// ─── Brands that are not enrolled ────────────────────────────────────────────

func TestNonEnrolledBrandKeepsItsExistingBehaviour(t *testing.T) {
	r := newRoutingRig(t)
	// Caller-selected MANUAL, any supplier, product not checked against items
	// or routes.
	m, err := r.create(tenantA, brandY, orderBrandY, productUnclassified, provisioning.RouteManual, "SYNTH_LEGACY")
	if err != nil {
		t.Fatalf("legacy manual: %v", err)
	}
	if m.FulfilmentRoute != provisioning.RouteManual || m.SupplierCode != "SYNTH_LEGACY" || m.RoutingPolicyID != "" {
		t.Fatalf("legacy manual record = %+v", m)
	}
	// No route means API, and the generic transitions still drive it.
	a, err := r.create(tenantA, brandY, orderBrandY, productUnclassified, "", "")
	if err != nil {
		t.Fatalf("legacy API: %v", err)
	}
	if a.FulfilmentRoute != provisioning.RouteAPI || a.RoutingPolicyID != "" {
		t.Fatalf("legacy API record = %+v", a)
	}
	// Creating the same product twice is still allowed, as before.
	if _, err := r.create(tenantA, brandY, orderBrandY, productUnclassified, "", ""); err != nil {
		t.Fatalf("legacy duplicate: %v", err)
	}
	if err := r.provs.StartProvisioning(actorCtx("api"), tenantA, a.ProvisioningID); err != nil {
		t.Fatalf("legacy start: %v", err)
	}
	if err := r.provs.ActivateProvisioning(actorCtx("api"), tenantA, a.ProvisioningID, "SYNTH-LEGACY-REF", ""); err != nil {
		t.Fatalf("legacy activate: %v", err)
	}
	if got := r.prov(a.ProvisioningID); got.Status != provisioning.StatusActivated || got.ProviderRef != "SYNTH-LEGACY-REF" {
		t.Fatalf("legacy record = %s/%s", got.Status, got.ProviderRef)
	}
}

// ─── API fulfilment ──────────────────────────────────────────────────────────

func TestAPIRoutedProductIsNotStartedWithoutAGatewayClient(t *testing.T) {
	r := newRoutingRig(t)
	p, err := r.create(tenantA, brandX, orderID, productAPI, "", "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	_, _, outboxBefore := r.counts()
	if err := r.provs.StartProvisioning(actorCtx("x"), tenantA, p.ProvisioningID); !errors.Is(err, ucprov.ErrAPIFulfilmentUnavailable) {
		t.Fatalf("start: %v, want ErrAPIFulfilmentUnavailable", err)
	}
	if err := r.provs.ActivateProvisioning(actorCtx("x"), tenantA, p.ProvisioningID, "CALLER-REF", "CALLER-LINE"); !errors.Is(err, ucprov.ErrAPIFulfilmentRequired) {
		t.Fatalf("generic activate: %v, want ErrAPIFulfilmentRequired", err)
	}
	got := r.prov(p.ProvisioningID)
	if got.Status != provisioning.StatusPending || got.ProviderRef != "" || got.NetworkIdentity != "" {
		t.Fatalf("record changed: %+v", got)
	}
	if _, tasks, outbox := r.counts(); tasks != 0 || outbox != outboxBefore {
		t.Fatalf("refused start wrote tasks=%d outbox=%d->%d", tasks, outboxBefore, outbox)
	}
}

func TestAPIRoutedProductIsNeverActivatedWithoutARealAdapterResponse(t *testing.T) {
	bad := []struct {
		name string
		res  *ucprov.APIFulfilmentResult
		err  error
		want error
	}{
		{"gateway error", nil, errors.New("synthetic timeout"), ucprov.ErrAPIFulfilmentFailed},
		{"gateway unavailable", nil, fmt.Errorf("dial: %w", ucprov.ErrAPIFulfilmentUnavailable), ucprov.ErrAPIFulfilmentUnavailable},
		{"no response", nil, nil, ucprov.ErrAPIFulfilmentFailed},
		{"no supplier reference", &ucprov.APIFulfilmentResult{Outcome: ucprov.APIOutcomeCompleted}, nil, ucprov.ErrAPIFulfilmentFailed},
		{"blank supplier reference", &ucprov.APIFulfilmentResult{Outcome: ucprov.APIOutcomeCompleted, SupplierReference: "  "}, nil, ucprov.ErrAPIFulfilmentFailed},
		{"unknown outcome", &ucprov.APIFulfilmentResult{Outcome: "OK", SupplierReference: "SYNTH-1"}, nil, ucprov.ErrAPIFulfilmentFailed},
	}
	for _, c := range bad {
		g := &fakeGateway{res: c.res, err: c.err}
		r := newRoutingRig(t, withGateway(g))
		p, err := r.create(tenantA, brandX, orderID, productAPI, "", "")
		if err != nil {
			t.Fatalf("%s: create: %v", c.name, err)
		}
		_, _, outboxBefore := r.counts()
		if err := r.provs.StartProvisioning(actorCtx("x"), tenantA, p.ProvisioningID); !errors.Is(err, c.want) {
			t.Errorf("%s: start err = %v, want %v", c.name, err, c.want)
		}
		got := r.prov(p.ProvisioningID)
		if got.Status != provisioning.StatusPending || got.ProviderRef != "" {
			t.Errorf("%s: record changed to %s ref=%q", c.name, got.Status, got.ProviderRef)
		}
		if _, _, outbox := r.counts(); outbox != outboxBefore {
			t.Errorf("%s: outbox grew", c.name)
		}
		if len(g.calls) != 1 || g.calls[0].IdempotencyKey != p.ProvisioningID {
			t.Errorf("%s: gateway calls = %+v", c.name, g.calls)
		}
	}
}

func TestAcceptedAPIRequestIsInProgressNotProvisioned(t *testing.T) {
	g := &fakeGateway{res: &ucprov.APIFulfilmentResult{Outcome: ucprov.APIOutcomeAccepted, SupplierReference: "SYNTH-ORDER-1"}}
	r := newRoutingRig(t, withGateway(g))
	p, err := r.create(tenantA, brandX, orderID, productAPI, "", "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := r.provs.StartProvisioning(actorCtx("x"), tenantA, p.ProvisioningID); err != nil {
		t.Fatalf("start: %v", err)
	}
	got := r.prov(p.ProvisioningID)
	if got.Status != provisioning.StatusInProgress || got.ProviderRef != "SYNTH-ORDER-1" {
		t.Fatalf("record = %s ref=%q, want IN_PROGRESS with the supplier reference", got.Status, got.ProviderRef)
	}
	// The caller still cannot declare it provisioned.
	if err := r.provs.ActivateProvisioning(actorCtx("x"), tenantA, p.ProvisioningID, "CALLER-REF", ""); !errors.Is(err, ucprov.ErrAPIFulfilmentRequired) {
		t.Fatalf("generic activate: %v", err)
	}
	// A repeated start does not call the gateway again.
	if err := r.provs.StartProvisioning(actorCtx("x"), tenantA, p.ProvisioningID); err == nil {
		t.Fatal("second start succeeded")
	}
	if len(g.calls) != 1 {
		t.Fatalf("gateway calls = %d, want 1", len(g.calls))
	}
	req := g.calls[0]
	if req.IdempotencyKey != p.ProvisioningID || req.TenantID != tenantA || req.BrandID != brandX || req.OrderID != orderID ||
		req.ProductID != productAPI || req.SupplierCode != supplierAPI || req.RoutingPolicyID != p.RoutingPolicyID {
		t.Fatalf("gateway request = %+v", req)
	}
}

func TestCompletedAPIResponseActivatesTheRecord(t *testing.T) {
	g := &fakeGateway{res: &ucprov.APIFulfilmentResult{Outcome: ucprov.APIOutcomeCompleted, SupplierReference: "SYNTH-ORDER-2", NetworkIdentity: "SYNTH-LINE-2"}}
	r := newRoutingRig(t, withGateway(g))
	p, err := r.create(tenantA, brandX, orderID, productAPI, "", "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	_, _, outboxBefore := r.counts()
	if err := r.provs.StartProvisioning(actorCtx("x"), tenantA, p.ProvisioningID); err != nil {
		t.Fatalf("start: %v", err)
	}
	got := r.prov(p.ProvisioningID)
	if got.Status != provisioning.StatusActivated || got.ProviderRef != "SYNTH-ORDER-2" || got.NetworkIdentity != "SYNTH-LINE-2" {
		t.Fatalf("record = %+v", got)
	}
	types := r.db.eventTypes()[outboxBefore:]
	if strings.Join(types, ",") != "provisioning.record.started.v1,provisioning.record.activated.v1" {
		t.Fatalf("events = %v", types)
	}
}

func TestAPIStartRequiresTheOrderInProvisioning(t *testing.T) {
	g := &fakeGateway{res: &ucprov.APIFulfilmentResult{Outcome: ucprov.APIOutcomeCompleted, SupplierReference: "SYNTH-3"}}
	r := newRoutingRig(t, withGateway(g))
	p, err := r.create(tenantA, brandX, orderID, productAPI, "", "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	o := r.db.orders[orderID]
	o.Status = order.StatusCancelled
	r.db.orders[orderID] = o
	if err := r.provs.StartProvisioning(actorCtx("x"), tenantA, p.ProvisioningID); !errors.Is(err, manualtask.ErrOrderNotProvisioning) {
		t.Fatalf("start: %v", err)
	}
	if len(g.calls) != 0 {
		t.Fatal("the gateway was called for an order that is not provisioning")
	}
}

// memOrderRecords lists an order's provisioning records (OrderRecordLister).
type memOrderRecords struct{ db *memDB }

func (m memOrderRecords) ListByOrder(_ context.Context, tenantID, orderID string) ([]*provisioning.ProvisioningRecord, error) {
	m.db.mu.Lock()
	defer m.db.mu.Unlock()
	var out []*provisioning.ProvisioningRecord
	for _, p := range m.db.provs {
		if p.TenantID == tenantID && p.OrderID == orderID {
			cp := p
			out = append(out, &cp)
		}
	}
	return out, nil
}
