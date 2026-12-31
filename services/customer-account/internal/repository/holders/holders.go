// Package holders asks other services, as this service's own platform account,
// which customer holds a SIM, line, order or bill, and what one customer has there.
package holders

import (
	"context"
	"net/http"

	"github.com/zoiko/zoikonex/packages/platform/serviceclient"

	"zoikonex/customer-account/internal/domain/search"
)

type Client struct {
	Orders, Billing, Payments, Fraud *serviceclient.Client
	// Carrier is ordering too, with more time: it waits for the carrier.
	Carrier *serviceclient.Client
}

func (c Client) Holders(ctx context.Context, tenantID, by, value string) ([]string, error) {
	svc := c.Orders
	if by == search.ByBill {
		svc = c.Billing
	}
	var out struct {
		CustomerIDs []string `json:"customer_ids"`
	}
	err := svc.Do(ctx, http.MethodPost, tenantID, "/v1/holder-lookups", map[string]string{"by": by, "value": value}, &out)
	return out.CustomerIDs, err
}
