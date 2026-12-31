package grpc

import (
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"zoikonex/order-management-provisioning/internal/catalogue"
)

// Issue #230: AddOrderItem for a product that is not ACTIVE.
func TestNotActiveMapsToFailedPrecondition(t *testing.T) {
	if got := status.Code(grpcErr(catalogue.ErrNotActive)); got != codes.FailedPrecondition {
		t.Fatalf("code %s", got)
	}
}
