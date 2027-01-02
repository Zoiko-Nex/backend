// Package figures reads a brand's month from billing and ordering, as this
// service's own account.
package figures

import (
	"context"
	"net/http"
	"net/url"

	"github.com/zoiko/zoikonex/packages/platform/serviceclient"

	dom "zoikonex/reporting-regulatory/internal/domain/monthlymail"
)

type Client struct{ Billing, Ordering *serviceclient.Client }

var _ dom.Figures = Client{}

func (c Client) Money(ctx context.Context, tenantID, brandID, month string) ([]dom.Money, error) {
	return read[dom.Money](ctx, c.Billing, tenantID, "/v1/billing-month", brandID, month)
}

func (c Client) Orders(ctx context.Context, tenantID, brandID, month string) ([]dom.Orders, error) {
	return read[dom.Orders](ctx, c.Ordering, tenantID, "/v1/order-month", brandID, month)
}

func read[T any](ctx context.Context, c *serviceclient.Client, tenantID, path, brandID, month string) ([]T, error) {
	var out struct {
		Months []T `json:"months"`
	}
	q := url.Values{"brand_id": {brandID}, "from": {month}, "to": {month}}
	return out.Months, c.Do(ctx, http.MethodGet, tenantID, path+"?"+q.Encode(), nil, &out)
}
