package catalogue

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zoiko/zoikonex/packages/platform/contextkeys"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

func TestMonthlyPrice(t *testing.T) {
	const product = `{"id":"p","status":"ACTIVE","product_name":"ZoikoCore","tax_category":"TELECOM","sellable":true}`
	const rule = `{"id":"r","product_id":"p","amount_minor_units":2999,"currency_code":"USD","charge_structure":"RECURRING","billing_period":"MONTHLY"}`
	for name, c := range map[string]struct {
		product, rule string
		want          error
	}{
		"good":              {product, rule, nil},
		"not cleared":       {strings.Replace(product, `"sellable":true`, `"sellable":false`, 1), rule, dom.ErrPriceUnusable},
		"inactive plan":     {strings.Replace(product, "ACTIVE", "RETIRED", 1), rule, dom.ErrPriceUnusable},
		"another plan":      {product, strings.Replace(rule, `"product_id":"p"`, `"product_id":"q"`, 1), dom.ErrPriceUnusable},
		"one-time charge":   {product, strings.Replace(rule, "RECURRING", "ONE_TIME", 1), dom.ErrPriceUnusable},
		"yearly":            {product, strings.Replace(rule, "MONTHLY", "ANNUAL", 1), dom.ErrPriceUnusable},
		"no longer valid":   {product, strings.Replace(rule, `{`, `{"effective_to":"2020-01-01T00:00:00Z",`, 1), dom.ErrPriceUnusable},
		"no tax category":   {strings.Replace(product, "TELECOM", "", 1), rule, dom.ErrPriceUnusable},
		"no such price":     {product, "", dom.ErrPriceUnusable},
		"unreadable answer": {product, "<html>", dom.ErrCatalogue},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer caller" {
				t.Errorf("%s: the caller's token was not sent", name)
			}
			body := c.rule
			if strings.HasPrefix(r.URL.Path, "/v1/products/") {
				body = c.product
			}
			if body == "" {
				w.WriteHeader(http.StatusNotFound)
			}
			_, _ = w.Write([]byte(body))
		}))
		got, err := NewHTTPClient(srv.URL).MonthlyPrice(contextkeys.WithBearerToken(context.Background(), "caller"), "p", "r")
		srv.Close()
		if !errors.Is(err, c.want) || (c.want == nil && (got.AmountMinorUnits != 2999 || got.TaxCategory != "TELECOM")) {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	if _, err := NewHTTPClient("http://127.0.0.1:0").MonthlyPrice(context.Background(), "p", "r"); !errors.Is(err, dom.ErrCatalogue) {
		t.Errorf("without a caller token: %v", err)
	}
}
