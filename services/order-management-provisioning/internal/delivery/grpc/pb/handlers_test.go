package pb

import (
	"context"
	"testing"

	"google.golang.org/grpc"
)

// Every unary handler must hand the call to the server's interceptor chain. The
// hand-written handlers used to discard it, so the tenant, logging and recovery
// interceptors registered in cmd/server/main.go never ran for any RPC.
func TestEveryHandlerRunsTheInterceptorWithItsFullMethod(t *testing.T) {
	descs := []grpc.ServiceDesc{_OrderService_serviceDesc, _ProvisioningService_serviceDesc, _SIMService_serviceDesc}
	total := 0
	for _, desc := range descs {
		for _, m := range desc.Methods {
			want := "/" + desc.ServiceName + "/" + m.MethodName
			var got string
			reached := false
			// The interceptor short-circuits, so the (nil) server is never called:
			// a handler that skipped the interceptor would panic here.
			intercept := func(ctx context.Context, req any, info *grpc.UnaryServerInfo, _ grpc.UnaryHandler) (any, error) {
				reached, got = true, info.FullMethod
				return nil, nil
			}
			if _, err := m.Handler(nil, context.Background(), func(any) error { return nil }, intercept); err != nil {
				t.Fatalf("%s: %v", want, err)
			}
			if !reached || got != want {
				t.Errorf("%s: interceptor reached=%v with FullMethod %q", want, reached, got)
			}
			total++
		}
	}
	if total != 11 {
		t.Fatalf("expected 11 unary methods across the three services, checked %d", total)
	}
}
