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

// A USAGE_BASED rule created before 000003 has no unit. The NOT VALID check
// still applies when such a row is updated, so repricing it must set the unit
// in the same update; doing so must succeed.
func TestLegacyUsageRuleRepricesWithUnit(t *testing.T) {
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
	tenant, brand, product, ruleID := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO catalogue.products (product_id, tenant_id, brand_id, product_name, product_type, currency_code)
		VALUES ($1::uuid, $2::uuid, $3::uuid, 'Data', 'POSTPAID', 'USD')`, product, tenant, brand); err != nil {
		t.Fatalf("seed product: %v", err)
	}
	// Recreate a pre-000003 row: lift the check, insert, put it back NOT VALID,
	// all in one transaction so the schema is unchanged afterwards.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`ALTER TABLE catalogue.price_rules DROP CONSTRAINT chk_price_usage_based_unit`,
		`INSERT INTO catalogue.price_rules (price_rule_id, product_id, tenant_id, brand_id, amount_minor_units, currency_code, charge_structure)
			VALUES ('` + ruleID + `'::uuid, '` + product + `'::uuid, '` + tenant + `'::uuid, '` + brand + `'::uuid, 100, 'USD', 'USAGE_BASED')`,
		`ALTER TABLE catalogue.price_rules ADD CONSTRAINT chk_price_usage_based_unit
			CHECK (charge_structure <> 'USAGE_BASED' OR usage_unit IS NOT NULL) NOT VALID`,
	} {
		if _, err := tx.Exec(ctx, q); err != nil {
			_ = tx.Rollback(ctx)
			t.Fatalf("seed legacy rule: %v", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	repo := NewPriceRuleRepository(pool)
	pr, err := repo.GetByID(ctx, tenant, ruleID)
	if err != nil || pr == nil {
		t.Fatalf("get legacy rule: %v", err)
	}
	// A second PATCH that read the row before the unit was set.
	stale := *pr
	if _, err := pr.Update(300, "USD", "HALF_UP", "", 0); err == nil {
		t.Fatal("repricing a legacy rule without a unit must be refused before the database")
	}
	if _, err := pr.Update(300, "USD", "HALF_UP", "BYTES", 1048576); err != nil {
		t.Fatal(err)
	}
	if err := repo.Update(ctx, pr); err != nil {
		t.Fatalf("update legacy rule with unit: %v", err)
	}
	got, err := repo.GetByID(ctx, tenant, ruleID)
	if err != nil || got.AmountMinorUnits != 300 || got.UsageUnit != "BYTES" || got.UsageUnitSize != 1048576 {
		t.Fatalf("after reprice: %+v, %v", got, err)
	}

	// The stale writer still holds no unit. Its write must not erase the unit
	// the first PATCH set: a unit, once set, is never overwritten.
	stale.AmountMinorUnits = 350
	stale.UsageUnitSize = 1
	if err := repo.Update(ctx, &stale); err != nil {
		t.Fatalf("stale update: %v", err)
	}
	got, err = repo.GetByID(ctx, tenant, ruleID)
	if err != nil || got.UsageUnit != "BYTES" || got.UsageUnitSize != 1048576 {
		t.Fatalf("stale update changed the unit: %+v, %v", got, err)
	}
}
