package postgres

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/product-catalogue-commercial/internal/domain/product"
)

// Issue #226 database tests. They run against a database migrated to 000004:
// INTEGRATION_TEST_DSN=postgres://... go test ./internal/repository/postgres/
// Every identifier, code and reference here is synthetic.

func mappingPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("INTEGRATION_TEST_DSN")
	if dsn == "" {
		t.Skip("INTEGRATION_TEST_DSN not set")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func createProduct(t *testing.T, repo product.ProductRepository, tenant, brand, productType string) *product.Product {
	t.Helper()
	p := &product.Product{}
	if _, err := p.Create("", tenant, brand, "GB", "GB-ENG", "Synthetic item", productType,
		"OFFLINE", "RECURRING", "GBP", "STANDARD", "", "", "", "", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(context.Background(), p); err != nil {
		t.Fatalf("create: %v", err)
	}
	return p
}

func storedSellable(t *testing.T, p *product.Product) bool {
	t.Helper()
	if p.Mapping.StoredSellable == nil {
		t.Fatal("StoredSellable not read back from the database")
	}
	return *p.Mapping.StoredSellable
}

// step applies a domain change and writes it, failing the test on error.
func step(t *testing.T, repo product.ProductRepository, p *product.Product, change func() (*product.ProductEvent, error)) {
	t.Helper()
	if _, err := change(); err != nil {
		t.Fatalf("domain: %v", err)
	}
	if err := repo.UpdateCarrierMapping(context.Background(), p); err != nil {
		t.Fatalf("update: %v", err)
	}
}

func TestDBNewProductsDefaultToUnmapped(t *testing.T) {
	pool := mappingPool(t)
	repo := NewProductRepository(pool)
	tenant, brand := uuid.NewString(), uuid.NewString()
	for _, typ := range []string{"ADDON", "VAS", "PREPAID", "POSTPAID"} {
		p := createProduct(t, repo, tenant, brand, typ)
		if p.Mapping.State != product.MappingUnmapped || storedSellable(t, p) {
			t.Errorf("%s: Create returned state=%s sellable=%v, want UNMAPPED and not sellable", typ, p.Mapping.State, *p.Mapping.StoredSellable)
		}
		got, err := repo.GetByID(context.Background(), tenant, p.ProductID)
		if err != nil || got == nil {
			t.Fatalf("%s: get: %v", typ, err)
		}
		if got.Mapping.State != product.MappingUnmapped || got.Mapping.EndToEndResult != product.EndToEndNotRun {
			t.Errorf("%s: state=%s e2e=%s, want UNMAPPED NOT_RUN", typ, got.Mapping.State, got.Mapping.EndToEndResult)
		}
		if storedSellable(t, got) || got.Mapping.Sellable() {
			t.Errorf("%s: a new product must not be sellable", typ)
		}
		if got.Mapping.CarrierCode != "" || got.Mapping.BillingCode != "" || got.Mapping.InternalSKU != "" {
			t.Errorf("%s: no code may be inferred", typ)
		}
	}
}

func TestDBFullApprovalIsSellableAndEachStepIsNot(t *testing.T) {
	pool := mappingPool(t)
	repo := NewProductRepository(pool)
	tenant, brand := uuid.NewString(), uuid.NewString()
	p := createProduct(t, repo, tenant, brand, "ADDON")
	now := time.Now().UTC()
	steps := []func() (*product.ProductEvent, error){
		func() (*product.ProductEvent, error) {
			return p.RecordCarrierMapping("DXT0001", "SYN-C-"+tenant[:8], "SYN-B-"+tenant[:8])
		},
		func() (*product.ProductEvent, error) { return p.RecordCarrierProof("proof-ref", "user-syn", now) },
		func() (*product.ProductEvent, error) { return p.VerifyCarrierMapping("user-syn", now) },
		func() (*product.ProductEvent, error) {
			return p.RecordEndToEndTest("PASSED", "e2e-ref", "user-syn", now)
		},
	}
	for i, s := range steps {
		step(t, repo, p, s)
		if storedSellable(t, p) {
			t.Fatalf("step %d: database reports sellable before every fact is recorded", i)
		}
	}
	step(t, repo, p, func() (*product.ProductEvent, error) {
		return p.RecordCommercialApproval("approval-ref", "user-syn", now)
	})
	got, _ := repo.GetByID(context.Background(), tenant, p.ProductID)
	if !storedSellable(t, got) || !got.Mapping.Sellable() || got.Mapping.State != product.MappingVerified {
		t.Fatalf("fully approved mapping must be sellable: %+v", got.Mapping)
	}
	if got.Mapping.InternalSKU != "DXT0001" || got.Mapping.CarrierCode != "SYN-C-"+tenant[:8] {
		t.Fatal("SKU and codes must round-trip separately")
	}

	// A failed re-test withdraws sellability in the database too.
	step(t, repo, got, func() (*product.ProductEvent, error) {
		return got.RecordEndToEndTest("FAILED", "e2e-ref-2", "user-syn", now)
	})
	if storedSellable(t, got) {
		t.Fatal("a failed end-to-end test must make the product unsellable")
	}
}

// The database computes sellable on its own: rows written straight through
// SQL, bypassing the application, are refused or stay unsellable.
func TestDBRefusesBypass(t *testing.T) {
	pool := mappingPool(t)
	repo := NewProductRepository(pool)
	ctx := context.Background()
	tenant, brand := uuid.NewString(), uuid.NewString()
	p := createProduct(t, repo, tenant, brand, "ADDON")
	id := p.ProductID

	mustFail := func(name, sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	mustFail("write sellable", `UPDATE catalogue.products SET sellable = true WHERE product_id=$1::uuid`, id)
	mustFail("exempt existing", `UPDATE catalogue.products SET carrier_mapping_state='EXEMPT_LEGACY' WHERE product_id=$1::uuid`, id)
	mustFail("insert exempt", `INSERT INTO catalogue.products (tenant_id, brand_id, product_name, product_type, currency_code, carrier_mapping_state)
		VALUES ($1::uuid, $2::uuid, 'x', 'PREPAID', 'GBP', 'EXEMPT_LEGACY')`, tenant, brand)
	mustFail("carrier code DXT0001", `UPDATE catalogue.products SET carrier_code='DXT0001', billing_code='SYN-B' WHERE product_id=$1::uuid`, id)
	mustFail("billing code dxt0002", `UPDATE catalogue.products SET carrier_code='SYN-C', billing_code=' dxt0002 ' WHERE product_id=$1::uuid`, id)
	mustFail("code equals sku", `UPDATE catalogue.products SET internal_sku='SYN-SKU', carrier_code='syn-sku', billing_code='SYN-B' WHERE product_id=$1::uuid`, id)
	mustFail("verified without proof", `UPDATE catalogue.products SET carrier_code='SYN-C', billing_code='SYN-B', carrier_mapping_state='VERIFIED',
		mapping_verified_at=now(), mapping_verified_by='u' WHERE product_id=$1::uuid`, id)
	mustFail("e2e passed without reference", `UPDATE catalogue.products SET e2e_test_result='PASSED' WHERE product_id=$1::uuid`, id)
	mustFail("approval without actor", `UPDATE catalogue.products SET commercial_approval_ref='a', commercially_approved_at=now() WHERE product_id=$1::uuid`, id)
	mustFail("unknown state", `UPDATE catalogue.products SET carrier_mapping_state='SELLABLE' WHERE product_id=$1::uuid`, id)

	// Approval and a passed test with no verified mapping: still unsellable.
	// Codes and facts in one statement: the reset trigger refuses it.
	mustFail("codes with facts", `UPDATE catalogue.products SET carrier_code='SYN-C', billing_code='SYN-B',
		commercial_approval_ref='a', commercially_approved_at=now(), commercially_approved_by='u' WHERE product_id=$1::uuid`, id)
	if _, err := pool.Exec(ctx, `UPDATE catalogue.products SET carrier_code='SYN-C', billing_code='SYN-B' WHERE product_id=$1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE catalogue.products SET
		e2e_test_result='PASSED', e2e_test_ref='e', e2e_test_recorded_at=now(), e2e_test_recorded_by='u',
		commercial_approval_ref='a', commercially_approved_at=now(), commercially_approved_by='u'
		WHERE product_id=$1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	var sellable bool
	if err := pool.QueryRow(ctx, `SELECT sellable FROM catalogue.products WHERE product_id=$1::uuid`, id).Scan(&sellable); err != nil || sellable {
		t.Fatalf("sellable=%v err=%v: an unverified mapping must not be sellable", sellable, err)
	}
}

func TestDBChangedCodesDiscardFacts(t *testing.T) {
	pool := mappingPool(t)
	repo := NewProductRepository(pool)
	ctx := context.Background()
	tenant, brand := uuid.NewString(), uuid.NewString()
	p := createProduct(t, repo, tenant, brand, "VAS")
	now := time.Now().UTC()
	step(t, repo, p, func() (*product.ProductEvent, error) { return p.RecordCarrierMapping("", "SYN-C-1", "SYN-B-1") })
	step(t, repo, p, func() (*product.ProductEvent, error) { return p.RecordCarrierProof("proof", "u", now) })
	step(t, repo, p, func() (*product.ProductEvent, error) { return p.VerifyCarrierMapping("u", now) })

	// Swapping the code under a verified mapping is refused.
	if _, err := pool.Exec(ctx, `UPDATE catalogue.products SET carrier_code='SYN-C-2' WHERE product_id=$1::uuid`, p.ProductID); err == nil {
		t.Fatal("changing a code while VERIFIED was accepted")
	}
	// Through the repository, a stale mapping write carrying facts is refused too.
	p.Mapping.CarrierCode = "SYN-C-3"
	if err := repo.UpdateCarrierMapping(ctx, p); !errors.Is(err, product.ErrMappingRejected) {
		t.Fatalf("err = %v, want ErrMappingRejected", err)
	}
	// Remapping through the domain resets the facts and is accepted.
	step(t, repo, p, func() (*product.ProductEvent, error) { return p.RecordCarrierMapping("", "SYN-C-4", "SYN-B-1") })
	if p.Mapping.State != product.MappingUnmapped || storedSellable(t, p) {
		t.Fatal("remapped product must be UNMAPPED and unsellable")
	}
}

func TestDBInternalSKUUniquePerBrand(t *testing.T) {
	pool := mappingPool(t)
	repo := NewProductRepository(pool)
	ctx := context.Background()
	tenant, brand := uuid.NewString(), uuid.NewString()
	a := createProduct(t, repo, tenant, brand, "ADDON")
	b := createProduct(t, repo, tenant, brand, "ADDON")
	step(t, repo, a, func() (*product.ProductEvent, error) { return a.RecordCarrierMapping("DXT0002", "SYN-C-A", "SYN-B-A") })
	if _, err := b.RecordCarrierMapping("dxt0002", "SYN-C-B", "SYN-B-B"); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdateCarrierMapping(ctx, b); !errors.Is(err, product.ErrDuplicateInternalSKU) {
		t.Fatalf("err = %v, want ErrDuplicateInternalSKU", err)
	}
	// Another tenant may use the same SKU.
	other := createProduct(t, repo, uuid.NewString(), uuid.NewString(), "ADDON")
	step(t, repo, other, func() (*product.ProductEvent, error) {
		return other.RecordCarrierMapping("DXT0002", "SYN-C-O", "SYN-B-O")
	})
}

func TestDBCrossTenantAccessIsRefused(t *testing.T) {
	pool := mappingPool(t)
	repo := NewProductRepository(pool)
	ctx := context.Background()
	tenant, brand, intruder := uuid.NewString(), uuid.NewString(), uuid.NewString()
	p := createProduct(t, repo, tenant, brand, "ADDON")

	if got, err := repo.GetByID(ctx, intruder, p.ProductID); err != nil || got != nil {
		t.Fatalf("cross-tenant GetByID returned %v, %v", got, err)
	}
	tx := NewTxManager(pool)
	if err := tx.WithinTransaction(ctx, func(ctx context.Context) error {
		got, err := repo.GetByIDForUpdate(ctx, intruder, p.ProductID)
		if err != nil || got != nil {
			t.Errorf("cross-tenant GetByIDForUpdate returned %v, %v", got, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	forged := *p
	forged.TenantID = intruder
	if _, err := forged.RecordCarrierMapping("", "SYN-C-X", "SYN-B-X"); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdateCarrierMapping(ctx, &forged); err == nil {
		t.Fatal("cross-tenant mapping write was accepted")
	}
	got, _ := repo.GetByID(ctx, tenant, p.ProductID)
	if got.Mapping.CarrierCode != "" {
		t.Fatal("cross-tenant write changed the product")
	}
}

// Existing operations keep working and never touch the mapping.
func TestDBLifecycleUpdateLeavesMappingAlone(t *testing.T) {
	pool := mappingPool(t)
	repo := NewProductRepository(pool)
	ctx := context.Background()
	tenant, brand := uuid.NewString(), uuid.NewString()
	p := createProduct(t, repo, tenant, brand, "ADDON")
	step(t, repo, p, func() (*product.ProductEvent, error) { return p.RecordCarrierMapping("", "SYN-C-L", "SYN-B-L") })
	stale, _ := repo.GetByID(ctx, tenant, p.ProductID)
	stale.Mapping = product.CarrierMapping{} // an update path that knows nothing of mappings
	if _, err := stale.SubmitForReview(); err != nil {
		t.Fatal(err)
	}
	if err := repo.Update(ctx, stale); err != nil {
		t.Fatalf("lifecycle update: %v", err)
	}
	got, _ := repo.GetByID(ctx, tenant, p.ProductID)
	if got.Status != product.StatusReview || got.Mapping.CarrierCode != "SYN-C-L" {
		t.Fatalf("status=%s carrier=%q", got.Status, got.Mapping.CarrierCode)
	}
	list, err := repo.List(ctx, tenant, brand, "", 10, 0)
	if err != nil || len(list) != 1 || list[0].Mapping.StoredSellable == nil {
		t.Fatalf("list: %v %v", list, err)
	}
}
