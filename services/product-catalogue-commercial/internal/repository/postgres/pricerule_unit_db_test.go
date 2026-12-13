package postgres

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/product-catalogue-commercial/internal/domain/pricerule"
)

// Runs against a migrated database: INTEGRATION_TEST_DSN=postgres://... go test ./...
func TestPriceRuleUsageUnitRoundTrip(t *testing.T) {
	dsn := os.Getenv("INTEGRATION_TEST_DSN")
	if dsn == "" {
		t.Skip("INTEGRATION_TEST_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tenant, brand, product := uuid.NewString(), uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO catalogue.products (product_id, tenant_id, brand_id, product_name, product_type, currency_code)
		VALUES ($1::uuid, $2::uuid, $3::uuid, 'Data', 'POSTPAID', 'GBP')`, product, tenant, brand); err != nil {
		t.Fatalf("seed product: %v", err)
	}
	repo := NewPriceRuleRepository(pool)
	pr := &pricerule.PriceRule{}
	if _, err := pr.Create("", product, "", tenant, brand, "", "GB", "GBP", "", "USAGE_BASED", "MONTHLY",
		"", "", "", "", 250, time.Now().UTC(), "BYTES", 1048576); err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(ctx, pr); err != nil {
		t.Fatalf("create: %v", err)
	}
	got, err := repo.GetByID(ctx, tenant, pr.PriceRuleID)
	if err != nil || got == nil {
		t.Fatalf("get: %v", err)
	}
	if got.UsageUnit != "BYTES" || got.UsageUnitSize != 1048576 {
		t.Fatalf("got %s x %d, want BYTES x 1048576", got.UsageUnit, got.UsageUnitSize)
	}
	list, err := repo.ListByProduct(ctx, tenant, product)
	if err != nil || len(list) != 1 || list[0].UsageUnit != "BYTES" {
		t.Fatalf("list: %+v, %v", list, err)
	}
	// The database refuses a new USAGE_BASED rule with no unit even if the
	// application check is bypassed.
	_, err = pool.Exec(ctx, `INSERT INTO catalogue.price_rules (product_id, tenant_id, brand_id, amount_minor_units, currency_code, charge_structure)
		VALUES ($1::uuid, $2::uuid, $3::uuid, 1, 'GBP', 'USAGE_BASED')`, product, tenant, brand)
	if err == nil {
		t.Fatal("USAGE_BASED rule without a unit was accepted")
	}
}
