// Package brandterms reads a brand's published terms from identity-tenancy, as
// this service's own platform account.
package brandterms

import (
	"context"
	"fmt"
	"net/http"
	"net/url"

	"github.com/zoiko/zoikonex/packages/platform/serviceclient"

	"zoikonex/customer-account/internal/domain/consent"
)

type Client struct{ Service *serviceclient.Client }

func (c Client) Terms(ctx context.Context, tenantID, brandID string) (t consent.Terms, err error) {
	if err = c.Service.Do(ctx, http.MethodGet, tenantID, "/v1/brands/"+url.PathEscape(brandID)+"/terms", nil, &t); err != nil {
		return t, fmt.Errorf("%w: %v", consent.ErrTermsUnavailable, err)
	}
	return t, nil
}
