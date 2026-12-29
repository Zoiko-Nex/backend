package grpc

import (
	"fmt"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"zoikonex/order-management-provisioning/internal/catalogue"
)

// Issue #226: catalogue refusals on AddOrderItem and CreateProvisioningRecord.
func TestCatalogueRefusalsMapToGRPCCodes(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want codes.Code
	}{
		{catalogue.ErrNotSellable, codes.FailedPrecondition},
		{catalogue.ErrNotInCatalogue, codes.FailedPrecondition},
		{fmt.Errorf("%w: catalogue request failed", catalogue.ErrSellabilityUnavailable), codes.Unavailable},
	} {
		if got := status.Code(grpcErr(tc.err)); got != tc.want {
			t.Errorf("%v: code %s, want %s", tc.err, got, tc.want)
		}
	}
}
