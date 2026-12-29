package catalogue

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"zoikonex/order-management-provisioning/internal/customeraccount"
)

// Issue #226 catalogue sellability client tests. Synthetic identifiers only.

const (
	tenant  = "11111111-1111-4111-8111-111111111111"
	product = "22222222-2222-4222-8222-222222222222"
	token   = "synthetic.jwt.token"
)

func authed(ctx context.Context) context.Context {
	ctx = customeraccount.WithBearerToken(ctx, token)
	return customeraccount.WithVerifiedTenantID(ctx, "ten_"+tenant)
}

func server(t *testing.T, status int, body string, hits *int32) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(hits, 1)
		if r.Method != http.MethodGet || r.URL.Path != "/v1/products/"+product+"/sellability" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer "+token {
			t.Errorf("caller token not forwarded: %q", r.Header.Get("Authorization"))
		}
		if r.Header.Get("X-Tenant-ID") != "" || r.URL.RawQuery != "" {
			t.Error("tenant must never be sent as request data")
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(s.Close)
	return s
}

func TestCheckSellableOutcomes(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"sellable", 200, `{"product_id":"` + product + `","sellable":true,"carrier_mapping_state":"VERIFIED"}`, nil},
		{"legacy exempt", 200, `{"product_id":"` + product + `","sellable":true,"carrier_mapping_state":"EXEMPT_LEGACY"}`, nil},
		{"unmapped", 200, `{"product_id":"` + product + `","sellable":false,"carrier_mapping_state":"UNMAPPED"}`, ErrNotSellable},
		{"product id upper-case", 200, `{"product_id":"` + strings.ToUpper(product) + `","sellable":true}`, nil},
		{"unknown product", 404, `{"code":"NOT_FOUND"}`, ErrNotInCatalogue},
		{"catalogue error", 500, `{}`, ErrSellabilityUnavailable},
		{"forbidden", 403, `{}`, ErrSellabilityUnavailable},
		{"redirect not followed", 302, ``, ErrSellabilityUnavailable},
		{"missing sellable", 200, `{"product_id":"` + product + `"}`, ErrSellabilityUnavailable},
		{"null sellable", 200, `{"product_id":"` + product + `","sellable":null}`, ErrSellabilityUnavailable},
		{"other product", 200, `{"product_id":"33333333-3333-4333-8333-333333333333","sellable":true}`, ErrSellabilityUnavailable},
		{"malformed", 200, `not json`, ErrSellabilityUnavailable},
		{"sellable as string", 200, `{"product_id":"` + product + `","sellable":"true"}`, ErrSellabilityUnavailable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var hits int32
			s := server(t, c.status, c.body, &hits)
			err := NewHTTPClient(s.URL+"/", nil).CheckSellable(authed(context.Background()), tenant, product)
			if c.want == nil && err != nil || c.want != nil && !errors.Is(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
			if hits != 1 {
				t.Fatalf("hits = %d, want 1", hits)
			}
		})
	}
}

func TestCheckSellableRefusesWithoutAsking(t *testing.T) {
	var hits int32
	s := server(t, 200, `{"product_id":"`+product+`","sellable":true}`, &hits)
	c := NewHTTPClient(s.URL, nil)
	ctx := context.Background()
	cases := []struct {
		name string
		c    *HTTPClient
		ctx  context.Context
		ten  string
		prod string
		want error
	}{
		{"no catalogue URL", NewHTTPClient("  ", nil), authed(ctx), tenant, product, ErrSellabilityUnavailable},
		{"nil client", nil, authed(ctx), tenant, product, ErrSellabilityUnavailable},
		{"no token", c, customeraccount.WithVerifiedTenantID(ctx, tenant), tenant, product, ErrSellabilityUnavailable},
		{"no verified tenant", c, customeraccount.WithBearerToken(ctx, token), tenant, product, ErrSellabilityUnavailable},
		{"acting for another tenant", c, authed(ctx), "99999999-9999-4999-8999-999999999999", product, ErrNotInCatalogue},
		{"empty tenant", c, authed(ctx), "", product, ErrSellabilityUnavailable},
		{"empty product", c, authed(ctx), tenant, "", ErrSellabilityUnavailable},
	}
	for _, tc := range cases {
		if err := tc.c.CheckSellable(tc.ctx, tc.ten, tc.prod); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}
	if hits != 0 {
		t.Fatalf("catalogue was asked %d times; refusals must not call it", hits)
	}
}

func TestCheckSellableCatalogueDown(t *testing.T) {
	s := httptest.NewServer(http.NotFoundHandler())
	url := s.URL
	s.Close()
	if err := NewHTTPClient(url, nil).CheckSellable(authed(context.Background()), tenant, product); !errors.Is(err, ErrSellabilityUnavailable) {
		t.Fatalf("err = %v, want ErrSellabilityUnavailable", err)
	}
}

// A manually supplied internal SKU as the product id is path-escaped and,
// being no catalogue product, refused.
func TestManualSKUAsProductIDIsRefused(t *testing.T) {
	var path string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.EscapedPath()
		w.WriteHeader(http.StatusNotFound)
	}))
	defer s.Close()
	for _, id := range []string{"DXT0001", "DXT0002", "DXT0001/../x"} {
		if err := NewHTTPClient(s.URL, nil).CheckSellable(authed(context.Background()), tenant, id); !errors.Is(err, ErrNotInCatalogue) {
			t.Errorf("%s: err = %v, want ErrNotInCatalogue", id, err)
		}
	}
	if !strings.HasPrefix(path, "/v1/products/DXT0001%2F..%2Fx/") {
		t.Fatalf("product id not path-escaped: %s", path)
	}
}

func TestCheckWithoutCheckerRefuses(t *testing.T) {
	if err := Check(context.Background(), nil, tenant, product); !errors.Is(err, ErrSellabilityUnavailable) {
		t.Fatalf("err = %v", err)
	}
}

func TestIsBlockedManualReference(t *testing.T) {
	for _, v := range []string{"DXT0001", "DXT0002", "dxt0001", " Dxt0002\t"} {
		if !IsBlockedManualReference(v) {
			t.Errorf("%q must be blocked", v)
		}
	}
	for _, v := range []string{"", "DXT0003", "DXT00011", "SYN-PLAN-1"} {
		if IsBlockedManualReference(v) {
			t.Errorf("%q must not be blocked", v)
		}
	}
}

func TestIsRefusal(t *testing.T) {
	for _, e := range []error{ErrNotSellable, ErrNotInCatalogue, ErrSellabilityUnavailable} {
		if !IsRefusal(e) {
			t.Errorf("%v", e)
		}
	}
	if IsRefusal(errors.New("other")) {
		t.Error("other error")
	}
}
