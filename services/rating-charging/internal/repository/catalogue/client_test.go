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
