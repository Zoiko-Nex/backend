package brandselling

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"zoikonex/order-management-provisioning/internal/customeraccount"
)

func TestOnlyAClearYesSells(t *testing.T) {
	const tenant = "11111111-1111-4111-8111-111111111111"
	for name, tc := range map[string]struct {
		status int
		body   string
		tenant string
		want   error
	}{
		"yes":            {200, `{"can_sell":true}`, tenant, nil},
		"no":             {200, `{"can_sell":false}`, tenant, ErrSetupIncomplete},
		"no answer":      {200, `{}`, tenant, ErrUnavailable},
		"not JSON":       {200, `x`, tenant, ErrUnavailable},
		"unknown brand":  {404, ``, tenant, ErrBrandNotFound},
		"identity fails": {500, ``, tenant, ErrUnavailable},
		"other tenant":   {200, `{"can_sell":true}`, "other", ErrBrandNotFound},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/brands/b1/selling" || r.Header.Get("Authorization") != "Bearer tok" {
				t.Errorf("%s: asked %s", name, r.URL.Path)
			}
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(tc.body))
		}))
		c, err := New(srv.URL + jwksPath)
		if err != nil {
			t.Fatal(err)
		}
		ctx := customeraccount.WithVerifiedTenantID(customeraccount.WithBearerToken(context.Background(), "tok"), tenant)
		if err := c.CheckSelling(ctx, tc.tenant, "b1"); !errors.Is(err, tc.want) || (tc.want == nil) != (err == nil) {
			t.Errorf("%s: %v", name, err)
		}
		srv.Close()
	}
	if err := (&Client{}).CheckSelling(context.Background(), tenant, "b1"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("no token: %v", err)
	}
	if _, err := New("http://identity:8080"); err == nil {
		t.Error("an address without the key path was accepted")
	}
}
