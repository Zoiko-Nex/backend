package http

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	pgstore "zoikonex/product-catalogue-commercial/internal/repository/postgres"

	"zoikonex/product-catalogue-commercial/internal/domain/product"
)

// Tests for GET /v1/products/{id}/commercial-version.
//
// The endpoint exists because ordering.orders and ordering.order_items both require
// catalog_version_id, yet no catalogue API returned a truthful one — the admin
// console was filling it with a hardcoded string. These tests pin the two things
// that matter: the version is actually returned, and a product with no version is
// refused rather than answered with an empty string a caller might store as if it
// were provenance.

type stubProductUC struct {
	products             map[string]*product.Product
	err                  error
	gotTenant, gotProdID string
}

func (s *stubProductUC) GetProduct(_ context.Context, tenantID, productID string) (*product.Product, error) {
	s.gotTenant, s.gotProdID = tenantID, productID
	if s.err != nil {
		return nil, s.err
	}
	return s.products[tenantID+"|"+productID], nil
}

func (s *stubProductUC) CreateProduct(context.Context, string, string, string, string, string, string, string, string, string, string, string, string, string, string, string, time.Time) (*product.Product, error) {
	return nil, nil
}
func (s *stubProductUC) ListProducts(context.Context, string, string, string, int, int) ([]*product.Product, error) {
	return nil, nil
}
func (s *stubProductUC) SubmitForReview(context.Context, string, string) error        { return nil }
func (s *stubProductUC) ActivateProduct(context.Context, string, string) error        { return nil }
func (s *stubProductUC) SuspendProduct(context.Context, string, string, string) error { return nil }
func (s *stubProductUC) RetireProduct(context.Context, string, string, string) error  { return nil }

func callCommercialVersion(uc *stubProductUC, tenantID, productID string) *httptest.ResponseRecorder {
	h := NewHTTPHandler(slog.New(slog.NewTextHandler(io.Discard, nil)), uc, nil, nil)
	req := httptest.NewRequest(http.MethodGet, "/v1/products/"+productID+"/commercial-version", nil)
	req.SetPathValue("id", productID)
	req = req.WithContext(context.WithValue(req.Context(), pgstore.TenantIDKey, tenantID))
	rec := httptest.NewRecorder()
	h.GetProductCommercialVersion(rec, req)
	return rec
}

func TestCommercialVersionReturnsThePinningFacts(t *testing.T) {
	from := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	uc := &stubProductUC{products: map[string]*product.Product{
		"tn_1|prod_1": {
			ProductID:        "prod_1",
			CatalogVersionID: "cat_2026_06",
			PolicyVersionID:  "pol_2026_06",
			Status:           "ACTIVE",
			EffectiveFrom:    from,
		},
	}}

	rec := callCommercialVersion(uc, "tn_1", "prod_1")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}

	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("response is not JSON: %v", err)
	}
	for field, want := range map[string]string{
		"product_id":         "prod_1",
		"catalog_version_id": "cat_2026_06",
		"policy_version_id":  "pol_2026_06",
		"status":             "ACTIVE",
	} {
		if got[field] != want {
			t.Errorf("%s = %v, want %q", field, got[field], want)
		}
	}
	if got["effective_from"] == nil {
		t.Error("effective_from is absent; a caller cannot tell when this version took effect")
	}
}

// The whole point of the endpoint is a truthful value, so a product with no catalog
// version must be refused. Returning 200 with an empty string would let a caller
// store nothing while believing it had provenance — the exact failure this replaces.
func TestCommercialVersionRefusesAProductWithNoCatalogVersion(t *testing.T) {
	uc := &stubProductUC{products: map[string]*product.Product{
		"tn_1|prod_1": {ProductID: "prod_1", CatalogVersionID: "", Status: "ACTIVE"},
	}}

	rec := callCommercialVersion(uc, "tn_1", "prod_1")
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422 (body: %s)", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "catalog_version_id") {
		t.Errorf("body %q should name the missing field so an operator knows what to fix", body)
	}
	// It must not answer with a usable-looking payload alongside the refusal.
	if strings.Contains(body, `"product_id"`) {
		t.Errorf("refusal leaked a partial commercial-version payload: %s", body)
	}
}

func TestCommercialVersionIsTenantScoped(t *testing.T) {
	uc := &stubProductUC{products: map[string]*product.Product{
		"tn_1|prod_1": {ProductID: "prod_1", CatalogVersionID: "cat_2026_06"},
	}}

	rec := callCommercialVersion(uc, "tn_2", "prod_1")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("a foreign tenant got %d for another tenant's product; want 404", rec.Code)
	}
	if uc.gotTenant != "tn_2" {
		t.Errorf("handler passed tenant %q, want the caller's own %q", uc.gotTenant, "tn_2")
	}
}

func TestCommercialVersionMissingProductIs404(t *testing.T) {
	rec := callCommercialVersion(&stubProductUC{products: map[string]*product.Product{}}, "tn_1", "nope")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

// A backend fault must not masquerade as "this product has no version", which would
// send an operator editing the catalogue instead of looking at an outage.
func TestCommercialVersionBackendFailureIs500(t *testing.T) {
	rec := callCommercialVersion(&stubProductUC{err: errors.New("db down")}, "tn_1", "prod_1")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "BUSINESS_RULE_VIOLATION") {
		t.Errorf("an outage was reported as a business rule violation: %s", rec.Body.String())
	}
}

// ZN-ADR-018 keeps these versions off the product/offer/price-rule representations.
// This endpoint returns them deliberately, but must not also start leaking tenancy
// or tracing fields.
func TestCommercialVersionDoesNotLeakTenancyOrTracingFields(t *testing.T) {
	uc := &stubProductUC{products: map[string]*product.Product{
		"forbidden_tenant|prod_1": {
			ProductID:        "prod_1",
			CatalogVersionID: "cat_2026_06",
			TenantID:         "forbidden_tenant",
			BrandID:          "forbidden_brand",
			CorrelationID:    "forbidden_correlation",
			TraceID:          "forbidden_trace",
			EvidenceID:       "forbidden_evidence",
			CountryCode:      "forbidden_country",
		},
	}}

	body := callCommercialVersion(uc, "forbidden_tenant", "prod_1").Body.String()
	for _, field := range []string{
		"forbidden", "tenant_id", "brand_id", "correlation_id", "trace_id",
		"evidence_id", "country_code",
	} {
		if strings.Contains(body, field) {
			t.Errorf("ZN-ADR-018 violation: %q reached the wire: %s", field, body)
		}
	}
}
