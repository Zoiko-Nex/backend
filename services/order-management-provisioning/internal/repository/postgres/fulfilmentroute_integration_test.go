//go:build integration

package postgres_test

// Database-backed tests for product fulfilment routing (issue #70), with
// migrations through 000006 applied. Synthetic data only.
//
//	OMP_INTEGRATION_DSN='postgres://…/omp?sslmode=disable' \
//	  go test -tags integration ./internal/repository/postgres/ -run Integration -v

import (
	"context"
	"errors"
	"testing"

	"zoikonex/order-management-provisioning/internal/domain/order"
	"zoikonex/order-management-provisioning/internal/domain/provisioning"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	"zoikonex/order-management-provisioning/internal/usecase/fulfilmentgate"
	ucmanual "zoikonex/order-management-provisioning/internal/usecase/manualtask"
	ucorder "zoikonex/order-management-provisioning/internal/usecase/order"
	ucprov "zoikonex/order-management-provisioning/internal/usecase/provisioning"
)

func registerRoute(t *testing.T, e env, tenant, brand, product, route, supplier, taskType string) string {
	t.Helper()
	var id string
	if err := e.pool.QueryRow(context.Background(), `
		INSERT INTO ordering.product_fulfilment_routes
			(tenant_id, brand_id, product_id, fulfilment_route, supplier_code, manual_task_type, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, 'it-test') RETURNING route_policy_id::text`,
		tenant, brand, product, route, supplier, taskType).Scan(&id); err != nil {
		t.Fatalf("register route: %v", err)
	}
	return id
}

func TestIntegrationProductRoutePolicy(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	repo := pgstore.NewFulfilmentRouteRepository(e.pool)
	tenantA, tenantB, brand, product := uuid(), uuid(), uuid(), uuid()

	if _, err := e.pool.Exec(ctx, `INSERT INTO ordering.fulfilment_routing_enrolments (tenant_id, brand_id) VALUES ($1, $2)`, tenantA, brand); err != nil {
		t.Fatalf("enrol: %v", err)
	}
	if ok, err := repo.IsEnrolled(ctx, tenantA, brand); err != nil || !ok {
		t.Fatalf("IsEnrolled(A) = %v, %v", ok, err)
	}
	if ok, err := repo.IsEnrolled(ctx, tenantB, brand); err != nil || ok {
		t.Fatalf("IsEnrolled(B) = %v, %v; tenant B must not see tenant A's enrolment", ok, err)
	}

	id := registerRoute(t, e, tenantA, brand, product, "MANUAL", "SYNTH_OPS", "MOBILE_ACTIVATION")
	p, err := repo.GetActive(ctx, tenantA, brand, product)
	if err != nil || p == nil || p.PolicyID != id || p.FulfilmentRoute != "MANUAL" || p.SupplierCode != "SYNTH_OPS" || p.ManualTaskType != "MOBILE_ACTIVATION" {
		t.Fatalf("GetActive = %+v, %v", p, err)
	}
	if p, err := repo.GetActive(ctx, tenantB, brand, product); err != nil || p != nil {
		t.Fatalf("tenant B read tenant A's route: %+v, %v", p, err)
	}

	// Constraints: one active route per product; MANUAL needs a supplier and
	// a supported task type; API carries no task type.
	if _, err := e.pool.Exec(ctx, `INSERT INTO ordering.product_fulfilment_routes (tenant_id, brand_id, product_id, fulfilment_route, supplier_code, manual_task_type) VALUES ($1,$2,$3,'MANUAL','SYNTH_OTHER','MOBILE_ACTIVATION')`,
		tenantA, brand, product); err == nil {
		t.Error("accepted a second active route for the product")
	}
	other := uuid()
	for _, b := range []struct{ route, supplier, task string }{
		{"MANUAL", "", "MOBILE_ACTIVATION"},
		{"MANUAL", "SYNTH_OPS", "SYNTHETIC_INSTALLATION"},
		{"API", "", "MOBILE_ACTIVATION"},
		{"BOTH", "", ""},
		{"API", "lower_case", ""},
	} {
		if _, err := e.pool.Exec(ctx, `INSERT INTO ordering.product_fulfilment_routes (tenant_id, brand_id, product_id, fulfilment_route, supplier_code, manual_task_type) VALUES ($1,$2,$3,$4,$5,$6)`,
			tenantA, brand, other, b.route, b.supplier, b.task); err == nil {
			t.Errorf("accepted %+v", b)
		}
	}

	// A route is never rewritten or deleted; it may only be retired.
	if _, err := e.pool.Exec(ctx, `UPDATE ordering.product_fulfilment_routes SET fulfilment_route='API', manual_task_type='', supplier_code='' WHERE route_policy_id=$1`, id); err == nil {
		t.Error("route was rewritten")
	}
	if _, err := e.pool.Exec(ctx, `DELETE FROM ordering.product_fulfilment_routes WHERE route_policy_id=$1`, id); err == nil {
		t.Error("route was deleted")
	}
	if _, err := e.pool.Exec(ctx, `UPDATE ordering.product_fulfilment_routes SET status='RETIRED', updated_by='it-test' WHERE route_policy_id=$1`, id); err != nil {
		t.Fatalf("retire: %v", err)
	}
	if p, err := repo.GetActive(ctx, tenantA, brand, product); err != nil || p != nil {
		t.Fatalf("retired route still active: %+v, %v", p, err)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE ordering.product_fulfilment_routes SET status='ACTIVE' WHERE route_policy_id=$1`, id); err == nil {
		t.Error("retired route was reactivated")
	}
}

func TestIntegrationRoutedProvisioningIsCreatedOncePerOrderProduct(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	tenant := uuid()
	o := newOrder(t, e, tenant)
	product := uuid()
	if _, err := e.ordUC.AddOrderItem(ctx, tenant, "", o.OrderID, product, "", "CAT-IT", "USD", "c", "t", 1, 100); err != nil {
		t.Fatalf("add item: %v", err)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO ordering.fulfilment_routing_enrolments (tenant_id, brand_id) VALUES ($1, $2)`, tenant, o.BrandID); err != nil {
		t.Fatalf("enrol: %v", err)
	}
	policyID := registerRoute(t, e, tenant, o.BrandID, product, "API", "SYNTH_API", "")
	uc := ucprov.WithProductRouting(e.provUC, ucprov.ProductRouting{
		Policies: pgstore.NewFulfilmentRouteRepository(e.pool), Items: e.items,
	})
	create := func() (*provisioning.ProvisioningRecord, error) {
		return uc.CreateProvisioningRecordWithRoute(ctx, "", "", "", o.OrderID, tenant, o.BrandID,
			o.CustomerID, o.AccountID, "", product, "", "SYNTHETIC", "US", "it-corr", "it-trace")
	}
	p, err := create()
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	var stored string
	if err := e.pool.QueryRow(ctx, `SELECT COALESCE(routing_policy_id::text,'') FROM ordering.provisioning_records WHERE provisioning_id=$1`, p.ProvisioningID).Scan(&stored); err != nil || stored != policyID {
		t.Fatalf("stored routing_policy_id = %q (%v), want %s", stored, err, policyID)
	}
	got, err := pgstore.NewProvisioningRepository(e.pool).GetByID(ctx, tenant, p.ProvisioningID)
	if err != nil || got == nil || got.RoutingPolicyID != policyID {
		t.Fatalf("read back = %+v, %v", got, err)
	}
	if _, err := create(); !errors.Is(err, provisioning.ErrDuplicateProvisioning) {
		t.Fatalf("second create: %v, want ErrDuplicateProvisioning", err)
	}
	// The policy reference is fixed.
	if _, err := e.pool.Exec(ctx, `UPDATE ordering.provisioning_records SET routing_policy_id=NULL WHERE provisioning_id=$1`, p.ProvisioningID); err == nil {
		t.Error("routing_policy_id was cleared")
	}
	// Starting it without an API client changes nothing.
	if err := uc.StartProvisioning(ctx, tenant, p.ProvisioningID); !errors.Is(err, ucprov.ErrAPIFulfilmentUnavailable) {
		t.Fatalf("start: %v", err)
	}
	if _, err := create(); !errors.Is(err, provisioning.ErrDuplicateProvisioning) {
		t.Fatal("duplicate allowed after refused start")
	}
}

// completingGateway stands in for an APIFulfilmentClient that reports the
// product in service.
type completingGateway struct{ calls int }

func (g *completingGateway) Fulfil(context.Context, ucprov.APIFulfilmentRequest) (*ucprov.APIFulfilmentResult, error) {
	g.calls++
	return &ucprov.APIFulfilmentResult{Outcome: ucprov.APIOutcomeCompleted, SupplierReference: "SYNTH-IT-REF"}, nil
}

// The order activation gate against the real repositories and transaction
// manager: an enrolled brand's order stays PROVISIONING until its API product
// is ACTIVATED by an adapter response, then activates.
func TestIntegrationOrderActivationWaitsForProductFulfilment(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	tenant := uuid()
	o := newOrder(t, e, tenant)
	product := uuid()
	if _, err := e.ordUC.AddOrderItem(ctx, tenant, "", o.OrderID, product, "", "CAT-IT", "USD", "c", "t", 1, 100); err != nil {
		t.Fatalf("add item: %v", err)
	}
	for _, step := range []func(context.Context, string, string) error{e.ordUC.ValidateOrder, e.ordUC.ConfirmOrder, e.ordUC.StartProvisioning} {
		if err := step(ctx, tenant, o.OrderID); err != nil {
			t.Fatalf("drive order to PROVISIONING: %v", err)
		}
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO ordering.fulfilment_routing_enrolments (tenant_id, brand_id) VALUES ($1, $2)`, tenant, o.BrandID); err != nil {
		t.Fatalf("enrol: %v", err)
	}
	registerRoute(t, e, tenant, o.BrandID, product, "API", "SYNTH_API", "")

	routes := pgstore.NewFulfilmentRouteRepository(e.pool)
	tasks := pgstore.NewManualTaskRepository(e.pool)
	gate := &fulfilmentgate.Gate{Policies: routes, Items: e.items, Records: pgstore.NewProvisioningOrderLister(e.pool), Tasks: tasks}
	outbox := pgstore.NewOutboxRepository(e.pool)
	tx := pgstore.NewTxManager(e.pool)
	store := ucmanual.Store{Tasks: tasks, Outbox: outbox}
	orders := ucorder.WithFulfilmentGate(
		ucorder.WithSellability(ucorder.NewOrderUsecaseWithManualTasks(store, e.orders, e.items, outbox, tx, allowCustomerAccountOwnership{}), allowSellable{}), gate)
	gw := &completingGateway{}
	provs := ucprov.WithProductRouting(
		ucprov.WithSellability(ucprov.NewProvisioningUsecaseWithManualFulfilment(store, pgstore.NewProvisioningRepository(e.pool), pgstore.NewSIMRepository(e.pool), outbox, tx, e.orders), allowSellable{}),
		ucprov.ProductRouting{Policies: routes, Items: e.items, API: gw})

	status := func() string {
		got, err := e.orders.GetByID(ctx, tenant, o.OrderID)
		if err != nil || got == nil {
			t.Fatalf("read order: %v", err)
		}
		return got.Status
	}

	if err := orders.ActivateOrder(ctx, tenant, o.OrderID); !errors.Is(err, fulfilmentgate.ErrFulfilmentIncomplete) {
		t.Fatalf("no record: %v", err)
	}
	p, err := provs.CreateProvisioningRecordWithRoute(ctx, "", "", "", o.OrderID, tenant, o.BrandID,
		o.CustomerID, o.AccountID, "", product, "", "SYNTHETIC", "US", "it-corr", "it-trace")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := orders.ActivateOrder(ctx, tenant, o.OrderID); !errors.Is(err, fulfilmentgate.ErrFulfilmentIncomplete) {
		t.Fatalf("PENDING record: %v", err)
	}
	if s := status(); s != order.StatusProvisioning {
		t.Fatalf("order = %s", s)
	}
	if err := provs.StartProvisioning(ctx, tenant, p.ProvisioningID); err != nil {
		t.Fatalf("start: %v", err)
	}
	if gw.calls != 1 {
		t.Fatalf("gateway calls = %d", gw.calls)
	}
	if err := orders.ActivateOrder(ctx, tenant, o.OrderID); err != nil {
		t.Fatalf("activate after fulfilment: %v", err)
	}
	if s := status(); s != order.StatusActive {
		t.Fatalf("order = %s, want ACTIVE", s)
	}
}
