package customeraccount

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zoiko/zoikonex/packages/platform/contextkeys"
)

func TestGetAccount(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer caller-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v1/accounts/acct-1":
			_, _ = w.Write([]byte(`{"id":"acct-1","customer_id":"cust-1","jurisdiction_code":"GB","data_residency_region":"eu-west-2"}`))
		case "/v1/accounts/acct-500":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c := NewHTTPClient(srv.URL + "/")
	ctx := contextkeys.WithBearerToken(context.Background(), "caller-token")

	a, err := c.GetAccount(ctx, "acct-1")
	if err != nil || a.JurisdictionCode != "GB" || a.DataResidencyRegion != "eu-west-2" || a.CustomerID != "cust-1" {
		t.Fatalf("got %+v, %v", a, err)
	}
	if _, err := c.GetAccount(ctx, "acct-missing"); !errors.Is(err, ErrAccountNotFound) {
		t.Errorf("404: err = %v, want ErrAccountNotFound", err)
	}
	if _, err := c.GetAccount(ctx, "acct-500"); !errors.Is(err, ErrLookupUnavailable) {
		t.Errorf("500: err = %v, want ErrLookupUnavailable", err)
	}
	if _, err := c.GetAccount(context.Background(), "acct-1"); !errors.Is(err, ErrLookupUnavailable) {
		t.Errorf("no caller token: err = %v, want ErrLookupUnavailable", err)
	}
}
