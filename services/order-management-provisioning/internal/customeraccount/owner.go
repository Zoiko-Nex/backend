package customeraccount

import (
	"context"

	"zoikonex/order-management-provisioning/internal/usecase/lineadoption"
)

// AccountOwner implements lineadoption.Accounts.
func (c *HTTPClient) AccountOwner(ctx context.Context, tenantID, brandID, accountID string) (*lineadoption.Owner, error) {
	a, err := c.GetAccount(ctx, tenantID, brandID, accountID)
	if err != nil {
		return nil, err
	}
	return &lineadoption.Owner{AccountID: a.ID, CustomerID: a.CustomerID, Jurisdiction: a.JurisdictionCode, Region: a.DataResidencyRegion}, nil
}
