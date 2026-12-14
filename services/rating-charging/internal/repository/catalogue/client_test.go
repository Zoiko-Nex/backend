package catalogue

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zoiko/zoikonex/packages/platform/contextkeys"
)

func TestClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer caller-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v1/products/p1":
			_, _ = w.Write([]byte(`{"id":"p1","tax_category":"TELECOM_DATA"}`))
		case "/v1/products/p1/price-rules":
			_, _ = w.Write([]byte(`{"price_rules":[{"id":"r1","charge_structure":"USAGE_BASED","amount_minor_units":250,"currency_code":"GBP","jurisdiction_code":"GB","effective_from":"2026-01-01T00:00:00Z","usage_unit":"BYTES","usage_unit_size":1048576}],"count":1}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c := NewHTTPClient(srv.URL)
	ctx := contextkeys.WithBearerToken(context.Background(), "caller-token")

	p, err := c.GetProduct(ctx, "p1")
	if err != nil || p.TaxCategory != "TELECOM_DATA" {
		t.Fatalf("product: %+v, %v", p, err)
	}
	rules, err := c.ListPriceRules(ctx, "p1")
	if err != nil || len(rules) != 1 || rules[0].UsageUnitSize != 1048576 || rules[0].EffectiveFrom.IsZero() {
		t.Fatalf("rules: %+v, %v", rules, err)
	}
	if _, err := c.GetProduct(ctx, "missing"); !errors.Is(err, ErrProductNotFound) {
		t.Errorf("missing product: %v", err)
	}
	if _, err := c.GetProduct(context.Background(), "p1"); !errors.Is(err, ErrLookupUnavailable) {
		t.Errorf("no token: %v", err)
	}
}

// A 401/403 from the catalogue is a permission problem for the caller, not an
// outage, and a product id in another letter case still names the same product.
func TestClientForbiddenAndIDCase(t *testing.T) {
	const id = "ab12cd34-0000-4000-8000-000000000002"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer rating-only" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(`{"id":"` + id + `","tax_category":"TELECOM"}`))
	}))
	defer srv.Close()
	c := NewHTTPClient(srv.URL)

	if _, err := c.GetProduct(contextkeys.WithBearerToken(context.Background(), "rating-only"), id); !errors.Is(err, ErrLookupForbidden) {
		t.Errorf("403: err = %v, want ErrLookupForbidden", err)
	}
	if _, err := c.ListPriceRules(contextkeys.WithBearerToken(context.Background(), "rating-only"), id); !errors.Is(err, ErrLookupForbidden) {
		t.Errorf("403 on price rules: err = %v, want ErrLookupForbidden", err)
	}
	if p, err := c.GetProduct(contextkeys.WithBearerToken(context.Background(), "full"), "AB12CD34-0000-4000-8000-000000000002"); err != nil || p == nil {
		t.Errorf("upper-case id: got %+v, %v; want the product", p, err)
	}
}
