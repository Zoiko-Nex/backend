package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"zoikonex/product-catalogue-commercial/internal/domain/product"
)

// Issue #230: the mapping fingerprint of a product is the same whether it is
// computed from the values written or from the row read back, however often it
// is read. PostgreSQL keeps microseconds and returns times in the session's
// zone; the serialization truncates to microseconds and converts to UTC.
// INTEGRATION_TEST_DSN as for the issue #226 tests. Every value is synthetic.

func TestDBMappingFingerprintIsStableAcrossReads(t *testing.T) {
	pool := mappingPool(t)
	repo := NewProductRepository(pool)
	ctx := context.Background()
	tenant, brand := uuid.NewString(), uuid.NewString()
	p := createProduct(t, repo, tenant, brand, "ADDON")
	// Nanoseconds and a non-UTC zone: both must vanish in the fingerprint.
	at := time.Date(2026, 12, 1, 9, 0, 0, 123456789, time.FixedZone("SYN", 5*3600+1800))
	step(t, repo, p, func() (*product.ProductEvent, error) {
		return p.RecordCarrierMapping("SYN-SKU-"+tenant[:8], "SYN-C-"+tenant[:8], "SYN-B-"+tenant[:8])
	})
	step(t, repo, p, func() (*product.ProductEvent, error) { return p.RecordCarrierProof("proof-ref", "user-syn", at) })
	step(t, repo, p, func() (*product.ProductEvent, error) { return p.VerifyCarrierMapping("user-syn", at) })
	step(t, repo, p, func() (*product.ProductEvent, error) {
		return p.RecordEndToEndTest("PASSED", "e2e-ref", "user-syn", at)
	})
	step(t, repo, p, func() (*product.ProductEvent, error) {
		return p.RecordCommercialApproval("approval-ref", "user-syn", at)
	})
	written, err := p.MappingFingerprint()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		got, err := repo.GetByID(ctx, tenant, p.ProductID)
		if err != nil || got == nil {
			t.Fatalf("read %d: %v", i, err)
		}
		fp, err := got.MappingFingerprint()
		if err != nil || fp != written {
			t.Fatalf("read %d: fingerprint %s, written %s (%v)", i, fp, written, err)
		}
	}

	// A later fact changes it: a failed end-to-end test, then a passed one
	// with another reference.
	step(t, repo, p, func() (*product.ProductEvent, error) {
		return p.RecordEndToEndTest("FAILED", "e2e-ref-2", "user-syn", at.Add(time.Hour))
	})
	got, _ := repo.GetByID(ctx, tenant, p.ProductID)
	failed, _ := got.MappingFingerprint()
	if failed == written {
		t.Fatal("a failed end-to-end test left the fingerprint unchanged")
	}
	step(t, repo, p, func() (*product.ProductEvent, error) {
		return p.RecordEndToEndTest("PASSED", "e2e-ref-3", "user-syn", at.Add(2*time.Hour))
	})
	got, _ = repo.GetByID(ctx, tenant, p.ProductID)
	passed, _ := got.MappingFingerprint()
	if passed == written || passed == failed {
		t.Fatal("a new end-to-end test left the fingerprint unchanged")
	}
}
