// Package disputes asks dunning-collections-disputes whether a bill is disputed,
// as this service's own platform account.
package disputes

import (
	"context"
	"errors"
	"net/http"

	"github.com/zoiko/zoikonex/packages/platform/serviceclient"
)

type Client struct{ Client *serviceclient.Client }

func (c Client) Open(ctx context.Context, tenantID, invoiceID string) (bool, error) {
	// A pointer: an answer without the field is not a "no".
	var a struct {
		Open *bool `json:"open"`
	}
	err := c.Client.Do(ctx, http.MethodPost, tenantID, "/v1/open-dispute-checks", map[string]string{"invoice_id": invoiceID}, &a)
	if err == nil && a.Open == nil {
		err = errors.New("no answer from /v1/open-dispute-checks")
	}
	return err == nil && *a.Open, err
}
