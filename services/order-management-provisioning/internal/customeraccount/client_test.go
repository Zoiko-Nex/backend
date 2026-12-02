package customeraccount

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHTTPClientValidateOwnership(t *testing.T) {
	tests := []struct {
		name            string
		customerStatus  int
		accountStatus   int
		accountCustomer string
		wantErr         error
	}{
		{name: "valid customer and account", customerStatus: http.StatusOK, accountStatus: http.StatusOK, accountCustomer: "customer-1"},
		{name: "customer belongs to another tenant", customerStatus: http.StatusNotFound, wantErr: ErrNotOwned},
		{name: "account belongs to another tenant", customerStatus: http.StatusOK, accountStatus: http.StatusNotFound, wantErr: ErrNotOwned},
		{name: "account is linked to another customer", customerStatus: http.StatusOK, accountStatus: http.StatusOK, accountCustomer: "customer-2", wantErr: ErrNotOwned},
		{name: "ownership lookup unavailable", customerStatus: http.StatusServiceUnavailable, wantErr: ErrLookupUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer signed-token" {
					t.Errorf("missing verified bearer token")
				}
				if r.Header.Get("X-Tenant-ID") != "" {
					t.Errorf("tenant must be derived from token, not a header")
				}
				switch r.URL.Path {
				case "/v1/customers/customer-1":
					status := tt.customerStatus
					if status == 0 {
						status = http.StatusOK
					}
					w.WriteHeader(status)
					if status == http.StatusOK {
						_, _ = fmt.Fprint(w, `{"id":"customer-1"}`)
					}
				case "/v1/accounts/account-1":
					status := tt.accountStatus
					if status == 0 {
						status = http.StatusOK
					}
					w.WriteHeader(status)
					if status == http.StatusOK {
						_, _ = fmt.Fprintf(w, `{"id":"account-1","customer_id":%q}`, tt.accountCustomer)
					}
				default:
					t.Errorf("unexpected lookup path %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			ctx := WithBearerToken(context.Background(), "signed-token")
			ctx = WithVerifiedTenantID(ctx, "tenant-from-claims")
			err := NewHTTPClient(server.URL, server.Client()).ValidateOwnership(ctx, "tenant-from-claims", "customer-1", "account-1")
			if tt.wantErr == nil && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Fatalf("got error %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestHTTPClientValidateOwnershipFailsClosed(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("lookup must not run without a verified token tenant")
	}))
	defer server.Close()

	ctx := WithBearerToken(context.Background(), "signed-token")
	err := NewHTTPClient(server.URL, server.Client()).ValidateOwnership(ctx, "tenant-1", "customer-1", "account-1")
	if !errors.Is(err, ErrNotOwned) {
		t.Fatalf("got error %v, want ErrNotOwned", err)
	}
}
