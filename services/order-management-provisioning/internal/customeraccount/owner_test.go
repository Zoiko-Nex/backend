package customeraccount

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAccountOwnerAsksForTheBrand(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("brand_id") != "brand-1" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"id":"account-1","customer_id":"customer-1","jurisdiction_code":"US-NY"}`))
	}))
	defer srv.Close()
	c := NewHTTPClient(srv.URL, srv.Client())
	ctx := WithVerifiedTenantID(WithBearerToken(context.Background(), "t"), "tenant-1")
	o, err := c.AccountOwner(ctx, "tenant-1", "brand-1", "account-1")
	if err != nil || o.CustomerID != "customer-1" || o.Jurisdiction != "US-NY" {
		t.Fatalf("%+v %v", o, err)
	}
	if _, err := c.AccountOwner(ctx, "tenant-1", "brand-2", "account-1"); !errors.Is(err, ErrNotOwned) {
		t.Errorf("another brand's account: %v", err)
	}
	if _, err := c.AccountOwner(ctx, "tenant-2", "brand-1", "account-1"); !errors.Is(err, ErrNotOwned) {
		t.Errorf("another tenant: %v", err)
	}
}
