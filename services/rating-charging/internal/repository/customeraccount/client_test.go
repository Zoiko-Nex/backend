package customeraccount

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zoiko/zoikonex/packages/platform/contextkeys"
)

// A 401/403 from customer-account is a permission problem for the caller, not
// an outage, and an id in another letter case still names the same account.
func TestGetAccountForbiddenAndIDCase(t *testing.T) {
	const id = "ab12cd34-0000-4000-8000-000000000001"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Authorization") {
		case "Bearer billing-only":
			w.WriteHeader(http.StatusForbidden)
		default:
			_, _ = w.Write([]byte(`{"id":"` + id + `","customer_id":"cust-1","jurisdiction_code":"US","data_residency_region":"us-east-1"}`))
		}
	}))
	defer srv.Close()
	c := NewHTTPClient(srv.URL)

	if _, err := c.GetAccount(contextkeys.WithBearerToken(context.Background(), "billing-only"), id); !errors.Is(err, ErrLookupForbidden) {
		t.Errorf("403: err = %v, want ErrLookupForbidden", err)
	}
	a, err := c.GetAccount(contextkeys.WithBearerToken(context.Background(), "full"), "AB12CD34-0000-4000-8000-000000000001")
	if err != nil || a.JurisdictionCode != "US" {
		t.Errorf("upper-case id: got %+v, %v; want the account", a, err)
	}
}
