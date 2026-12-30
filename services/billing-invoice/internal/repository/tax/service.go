package tax

import (
	"context"
	"net/http"

	"github.com/zoiko/zoikonex/packages/platform/serviceclient"
)

// ServiceClient asks for tax decisions as this service's own platform account,
// for work with no user behind it: the monthly bill run.
type ServiceClient struct{ client *serviceclient.Client }

func NewServiceClient(cfg serviceclient.Config) *ServiceClient {
	return &ServiceClient{client: serviceclient.New(cfg, nil)}
}

func (c *ServiceClient) DetermineTaxFor(ctx context.Context, tenantID string, req *DecisionRequest) (*DecisionResponse, error) {
	var out DecisionResponse
	if err := c.client.Do(ctx, http.MethodPost, tenantID, "/v1/service-tax-decisions", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
