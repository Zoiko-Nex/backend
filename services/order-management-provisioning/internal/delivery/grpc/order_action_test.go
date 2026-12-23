package grpc

import (
	"context"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

type methodStream struct{ method string }

func (s methodStream) Method() string               { return s.method }
func (s methodStream) SetHeader(metadata.MD) error  { return nil }
func (s methodStream) SendHeader(metadata.MD) error { return nil }
func (s methodStream) SetTrailer(metadata.MD) error { return nil }

// Get and List RPCs read; every other RPC writes, as on HTTP (#117).
func TestOrderAction(t *testing.T) {
	for method, want := range map[string]string{
		"/order.OrderService/GetOrder":                  "order:read",
		"/order.OrderService/ListOrderItems":            "order:read",
		"/order.OrderService/CreateOrder":               "order:write",
		"/order.OrderService/UpdateOrder":               "order:write",
		"/order.ProvisioningService/CreateProvisioning": "order:write",
		"": "order:write",
	} {
		ctx := grpc.NewContextWithServerTransportStream(context.Background(), methodStream{method})
		if got := OrderAction(ctx); got != want {
			t.Errorf("OrderAction(%q) = %q, want %q", method, got, want)
		}
	}
}
