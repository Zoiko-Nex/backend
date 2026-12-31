package catalogue

import (
	"context"
	"errors"
	"testing"
)

// Issue #230: a new order item needs the product ACTIVE; provisioning only
// needs it sellable. Synthetic identifiers only.

func TestCheckOrderableNeedsActiveStatus(t *testing.T) {
	cases := []struct {
		name, body string
		want       error
	}{
		{"active", `{"product_id":"` + product + `","status":"ACTIVE","sellable":true}`, nil},
		{"draft", `{"product_id":"` + product + `","status":"DRAFT","sellable":true}`, ErrNotActive},
		{"review", `{"product_id":"` + product + `","status":"REVIEW","sellable":true}`, ErrNotActive},
		{"suspended", `{"product_id":"` + product + `","status":"SUSPENDED","sellable":true}`, ErrNotActive},
		{"retired", `{"product_id":"` + product + `","status":"RETIRED","sellable":true}`, ErrNotActive},
		{"lower-case active is not ACTIVE", `{"product_id":"` + product + `","status":"active","sellable":true}`, ErrNotActive},
		{"no status", `{"product_id":"` + product + `","sellable":true}`, ErrSellabilityUnavailable},
		{"active but unsellable", `{"product_id":"` + product + `","status":"ACTIVE","sellable":false}`, ErrNotSellable},
	}
	for _, c := range cases {
		var hits int32
		s := server(t, 200, c.body, &hits)
		err := NewHTTPClient(s.URL, nil).CheckOrderable(authed(context.Background()), tenant, product)
		if (c.want == nil && err != nil) || (c.want != nil && !errors.Is(err, c.want)) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
		}
		if hits != 1 {
			t.Errorf("%s: %d catalogue calls", c.name, hits)
		}
	}
}

// The provisioning check is unchanged: a retired but sellable product passes
// CheckSellable, so an order accepted before retirement is still provisioned.
func TestCheckSellableIgnoresStatus(t *testing.T) {
	for _, status := range []string{"RETIRED", "SUSPENDED", "DRAFT", ""} {
		var hits int32
		s := server(t, 200, `{"product_id":"`+product+`","status":"`+status+`","sellable":true}`, &hits)
		if err := NewHTTPClient(s.URL, nil).CheckSellable(authed(context.Background()), tenant, product); err != nil {
			t.Errorf("%q: provisioning check refused: %v", status, err)
		}
	}
}

type sellableOnly struct{}

func (sellableOnly) CheckSellable(context.Context, string, string) error { return nil }

func TestCheckOrderRefusesACheckerWithoutStatus(t *testing.T) {
	if err := CheckOrder(context.Background(), sellableOnly{}, tenant, product); !errors.Is(err, ErrSellabilityUnavailable) {
		t.Fatalf("err = %v", err)
	}
	if err := CheckOrder(context.Background(), nil, tenant, product); !errors.Is(err, ErrSellabilityUnavailable) {
		t.Fatalf("nil checker: err = %v", err)
	}
	if !IsRefusal(ErrNotActive) {
		t.Fatal("ErrNotActive is a refusal")
	}
}
