package product_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/product-catalogue-commercial/internal/domain/product"
	"zoikonex/product-catalogue-commercial/internal/repository/postgres"
	productUC "zoikonex/product-catalogue-commercial/internal/usecase/product"
)

func TestDBAllowances(t *testing.T) {
	dsn := os.Getenv("INTEGRATION_TEST_DSN")
	if dsn == "" {
		t.Skip("INTEGRATION_TEST_DSN not set")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	tenant := uuid.NewString()
	ctx := context.WithValue(context.Background(), postgres.TenantIDKey, tenant)
	repo := postgres.NewProductRepository(pool)
	products := productUC.NewProductUsecase(repo, postgres.NewOutboxRepository(pool), postgres.NewTxManager(pool))
	u, ok := productUC.NewAllowances(products, postgres.NewAllowanceRepository(pool))
	mapping, ok2 := productUC.AsCarrierMappingUsecase(products)
	if !ok || !ok2 {
		t.Fatal("usecase")
	}
	made, err := products.CreateProduct(ctx, "", tenant, uuid.NewString(), "US", "US", "Synthetic plan", "PREPAID", "ONLINE", "RECURRING", "USD", "STANDARD",
		"", "", "", "", time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	id := made.ProductID
	must := func(_ any, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	data := product.Allowance{Service: "DATA", Amount: 5, Unit: "GB", AfterLimit: "SLOWED"}
	calls := product.Allowance{Service: "CALLS", Unlimited: true}

	for name, list := range map[string][]product.Allowance{
		"nothing":            nil,
		"unknown service":    {{Service: "FAX", Unlimited: true}},
		"twice":              {data, data},
		"no amount":          {{Service: "TEXTS", Unit: "MESSAGES"}},
		"wrong unit":         {{Service: "CALLS", Amount: 5, Unit: "GB"}},
		"unlimited and 5":    {{Service: "DATA", Unlimited: true, Amount: 5, Unit: "GB"}},
		"data without after": {{Service: "DATA", Amount: 5, Unit: "GB"}},
	} {
		if _, err := u.Set(ctx, tenant, id, "a", list); !errors.Is(err, product.ErrInvalidAllowance) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := u.Set(ctx, uuid.NewString(), id, "a", []product.Allowance{data}); !errors.Is(err, productUC.ErrProductNotFound) {
		t.Errorf("another tenant: %v", err)
	}

	// Cleared for sale, then changed: the approval was for other contents.
	must(mapping.RecordCarrierMapping(ctx, tenant, id, "", "SYN-CARRIER", "SYN-BILLING"))
	must(mapping.RecordCarrierProof(ctx, tenant, id, "a", "proof"))
	must(mapping.VerifyCarrierMapping(ctx, tenant, id, "a"))
	must(mapping.RecordEndToEndTest(ctx, tenant, id, "a", "PASSED", "test"))
	must(mapping.RecordCommercialApproval(ctx, tenant, id, "a", "approval"))
	if p, err := repo.GetByID(ctx, tenant, id); err != nil || !p.Mapping.Sellable() {
		t.Fatalf("not sellable, %v", err)
	}
	must(u.Set(ctx, tenant, id, "a", []product.Allowance{calls, data}))
	p, err := repo.GetByID(ctx, tenant, id)
	if err != nil || p.Mapping.Sellable() || strings.Join(p.Mapping.MissingConditions(), ",") != "COMMERCIAL_APPROVAL" {
		t.Fatalf("after a change: %+v, %v", p.Mapping, err)
	}
	got, err := u.Get(ctx, tenant, id)
	if err != nil || len(got.Allowances) != 2 || got.Allowances[0] != data || got.Allowances[1] != calls || got.RecordedBy != "a" || got.RecordedAt == nil {
		t.Fatalf("%+v, %v", got, err)
	}
	must(u.Set(ctx, tenant, id, "a", []product.Allowance{calls})) // still a draft

	if _, err := pool.Exec(ctx, `UPDATE catalogue.products SET status = 'ACTIVE' WHERE product_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := u.Set(ctx, tenant, id, "a", []product.Allowance{data}); !errors.Is(err, product.ErrAllowancesFixed) {
		t.Errorf("changed on sale: %v", err)
	}
	var events int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM catalogue.outbox WHERE aggregate_id = $1 AND event_type = 'catalogue.product.allowances_recorded.v1'
		AND payload_json->'payload'->'allowances' IS NOT NULL`, id).Scan(&events); err != nil || events != 2 {
		t.Errorf("%d events, %v", events, err)
	}
}
