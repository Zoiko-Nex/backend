//go:build integration

package postgres_test

// Issue #226: migration 000014 refuses DXT0001 and DXT0002 as a product
// fulfilment route's plan or billing reference.
//
//	OMP_INTEGRATION_DSN='postgres://…/omp?sslmode=disable' \
//	  go test -tags integration ./internal/repository/postgres/ -run BlockedReference -v

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func blockedRefPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("OMP_INTEGRATION_DSN")
	if dsn == "" {
		t.Skip("OMP_INTEGRATION_DSN not set")
	}
	p, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

func TestIntegrationRouteBlockedReference(t *testing.T) {
	pool := blockedRefPool(t)
	ctx := context.Background()
	insert := func(plan, billing string) error {
		_, err := pool.Exec(ctx, `
			INSERT INTO ordering.product_fulfilment_routes
				(tenant_id, brand_id, product_id, fulfilment_route, supplier_code, plan_reference, billing_reference, created_by)
			VALUES ($1, $2, $3, 'API', 'SYNTH_SUPPLIER', $4, $5, 'it-test')`,
			uuid(), uuid(), uuid(), plan, billing)
		return err
	}
	for _, tc := range []struct{ plan, billing string }{
		{"DXT0001", "syn-billing"}, {"syn-plan", "DXT0002"}, {"dxt0002", "syn-billing"}, {"syn-plan", " Dxt0001 "},
	} {
		if err := insert(tc.plan, tc.billing); err == nil {
			t.Errorf("route with plan=%q billing=%q was accepted", tc.plan, tc.billing)
		}
	}
	if err := insert("syn-plan", "syn-billing"); err != nil {
		t.Fatalf("ordinary route refused: %v", err)
	}

	// A route registered before 000014 (simulated by lifting the check) can
	// still be retired, and cannot be re-activated.
	tenant, brand, product := uuid(), uuid(), uuid()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `ALTER TABLE ordering.product_fulfilment_routes DROP CONSTRAINT chk_route_references_not_internal_sku`); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := tx.QueryRow(ctx, `
		INSERT INTO ordering.product_fulfilment_routes
			(tenant_id, brand_id, product_id, fulfilment_route, supplier_code, plan_reference, billing_reference, created_by)
		VALUES ($1, $2, $3, 'API', 'SYNTH_SUPPLIER', 'DXT0001', 'syn-billing', 'it-test') RETURNING route_policy_id::text`,
		tenant, brand, product).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `ALTER TABLE ordering.product_fulfilment_routes ADD CONSTRAINT chk_route_references_not_internal_sku CHECK (
		status = 'RETIRED' OR (upper(btrim(plan_reference)) NOT IN ('DXT0001','DXT0002') AND upper(btrim(billing_reference)) NOT IN ('DXT0001','DXT0002'))) NOT VALID`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE ordering.product_fulfilment_routes SET status='RETIRED' WHERE route_policy_id=$1::uuid`, id); err != nil {
		t.Fatalf("retiring a pre-000014 route refused: %v", err)
	}
}
