//go:build integration

package postgres_test

// Database-backed tenant-isolation tests: the real repositories, transaction
// manager and usecases against PostgreSQL with migrations through 000004 applied.
//
//	OMP_INTEGRATION_DSN='postgres://…/omp?sslmode=disable' \
//	  go test -tags integration ./internal/repository/postgres/ -run Integration -v
//
// Without the build tag this file is not compiled; without the DSN it skips. It
// creates its own randomly-keyed tenants and orders, so it does not depend on, or
// disturb, existing rows.

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/order-management-provisioning/internal/domain/order"
	"zoikonex/order-management-provisioning/internal/domain/orderitem"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	ucorder "zoikonex/order-management-provisioning/internal/usecase/order"
	ucprov "zoikonex/order-management-provisioning/internal/usecase/provisioning"
)

func uuid() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

type allowCustomerAccountOwnership struct{}

func (allowCustomerAccountOwnership) ValidateOwnership(context.Context, string, string, string) error {
	return nil
}

type env struct {
	pool   *pgxpool.Pool
	items  orderitem.OrderItemRepository
	orders order.OrderRepository
	ordUC  ucorder.OrderUsecase
	provUC ucprov.ProvisioningUsecase
}

func setup(t *testing.T) env {
	t.Helper()
	dsn := os.Getenv("OMP_INTEGRATION_DSN")
	if dsn == "" {
		t.Skip("OMP_INTEGRATION_DSN not set")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	tx := pgstore.NewTxManager(pool)
	orders := pgstore.NewOrderRepository(pool)
	items := pgstore.NewOrderItemRepository(pool)
	outbox := pgstore.NewOutboxRepository(pool)
	return env{
		pool: pool, items: items, orders: orders,
		ordUC:  ucorder.WithSellability(ucorder.NewOrderUsecase(orders, items, outbox, tx, allowCustomerAccountOwnership{}), allowSellable{}),
		provUC: ucprov.WithSellability(ucprov.NewProvisioningUsecase(pgstore.NewProvisioningRepository(pool), pgstore.NewSIMRepository(pool), outbox, tx, orders), allowSellable{}),
	}
}

func newOrder(t *testing.T, e env, tenantID string) *order.Order {
	t.Helper()
	o, err := e.ordUC.CreateOrder(context.Background(), uuid(), tenantID, uuid(), uuid(), uuid(), "",
		order.TypeNewService, "CAT-IT", "", "US", "US", "USD", "it-corr", "it-trace")
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	return o
}

func TestIntegrationOrderItemTenantIsolation(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	tenantA, tenantB := uuid(), uuid()
	orderA := newOrder(t, e, tenantA)
	newOrder(t, e, tenantB)

	// Same-tenant write and read through the real usecase and transaction.
	item, err := e.ordUC.AddOrderItem(ctx, tenantA, "", orderA.OrderID, uuid(), "", "CAT-IT", "USD", "c", "t", 2, 1500)
	if err != nil {
		t.Fatalf("same-tenant AddOrderItem: %v", err)
	}
	var stored string
	if err := e.pool.QueryRow(ctx, `SELECT tenant_id::text FROM ordering.order_items WHERE order_item_id=$1`, item.OrderItemID).Scan(&stored); err != nil || stored != tenantA {
		t.Fatalf("item row tenant_id = %q (%v), want %s", stored, err, tenantA)
	}
	got, err := e.ordUC.ListOrderItems(ctx, tenantA, orderA.OrderID)
	if err != nil || len(got) != 1 || got[0].TenantID != tenantA {
		t.Fatalf("same-tenant ListOrderItems: %v, %+v", err, got)
	}

	// Tenant B, knowing A's ids, gets nothing and writes nothing.
	if _, err := e.ordUC.AddOrderItem(ctx, tenantB, "", orderA.OrderID, uuid(), "", "CAT-IT", "USD", "c", "t", 1, 1); !errors.Is(err, ucorder.ErrOrderNotFound) {
		t.Fatalf("cross-tenant AddOrderItem: expected ErrOrderNotFound, got %v", err)
	}
	if got, err := e.ordUC.ListOrderItems(ctx, tenantB, orderA.OrderID); !errors.Is(err, ucorder.ErrOrderNotFound) || got != nil {
		t.Fatalf("cross-tenant ListOrderItems: %v, %+v", err, got)
	}
	if o, err := e.ordUC.GetOrder(ctx, tenantB, orderA.OrderID); err != nil || o != nil {
		t.Fatalf("cross-tenant GetOrder returned %+v, %v", o, err)
	}
	if err := e.ordUC.CancelOrder(ctx, tenantB, orderA.OrderID, "x"); err == nil {
		t.Fatal("cross-tenant CancelOrder succeeded")
	}

	// Repository level: the item queries are filtered on the item's own tenant.
	if rows, err := e.items.ListByOrder(ctx, tenantB, orderA.OrderID); err != nil || len(rows) != 0 {
		t.Fatalf("repo ListByOrder(tenantB, orderA) = %d rows, %v", len(rows), err)
	}
	if row, err := e.items.GetByID(ctx, tenantB, item.OrderItemID); err != nil || row != nil {
		t.Fatalf("repo GetByID(tenantB, itemA) = %+v, %v", row, err)
	}
	if row, err := e.items.GetByID(ctx, tenantA, item.OrderItemID); err != nil || row == nil || row.TenantID != tenantA {
		t.Fatalf("repo GetByID(tenantA, itemA) = %+v, %v", row, err)
	}

	// Database level: even bypassing the usecase, the composite FK rejects an item
	// whose tenant differs from its order's tenant.
	err = e.items.Create(ctx, &orderitem.OrderItem{
		OrderID: orderA.OrderID, TenantID: tenantB, ProductID: uuid(),
		CatalogVersionID: "CAT-IT", Quantity: 1, CurrencyCode: "USD", Status: "PENDING",
	})
	if err == nil {
		t.Fatal("repository inserted a tenant-B item onto tenant A's order")
	}
	t.Logf("direct cross-tenant insert rejected by the database: %v", err)
}

func TestIntegrationProvisioningRequiresTheOrdersTenant(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	tenantA, tenantB := uuid(), uuid()
	orderA := newOrder(t, e, tenantA)

	create := func(tenantID string) error {
		_, err := e.provUC.CreateProvisioningRecord(ctx, "", orderA.OrderID, tenantID, uuid(), orderA.CustomerID, orderA.AccountID, "",
			uuid(), "net-it", "MOBILE_VOICE", "US", "c", "t")
		return err
	}
	if err := create(tenantB); !errors.Is(err, ucprov.ErrOrderNotFound) {
		t.Fatalf("cross-tenant CreateProvisioningRecord: expected ErrOrderNotFound, got %v", err)
	}
	var n int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM ordering.provisioning_records WHERE order_id=$1`, orderA.OrderID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("provisioning rows for order A after the refused call: %d (%v)", n, err)
	}
	// Same tenant, but a customer/account that is not the order's: refused, nothing written.
	if _, err := e.provUC.CreateProvisioningRecord(ctx, "", orderA.OrderID, tenantA, uuid(), uuid(), orderA.AccountID, "",
		uuid(), "net-it", "MOBILE_VOICE", "US", "c", "t"); !errors.Is(err, ucprov.ErrOrderPartyMismatch) {
		t.Fatalf("mismatched customer: expected ErrOrderPartyMismatch, got %v", err)
	}
	if _, err := e.provUC.CreateProvisioningRecord(ctx, "", orderA.OrderID, tenantA, uuid(), orderA.CustomerID, uuid(), "",
		uuid(), "net-it", "MOBILE_VOICE", "US", "c", "t"); !errors.Is(err, ucprov.ErrOrderPartyMismatch) {
		t.Fatalf("mismatched account: expected ErrOrderPartyMismatch, got %v", err)
	}
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM ordering.provisioning_records WHERE order_id=$1`, orderA.OrderID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("provisioning rows after the mismatched calls: %d (%v)", n, err)
	}
	if err := create(tenantA); err != nil {
		t.Fatalf("same-tenant CreateProvisioningRecord: %v", err)
	}
}
