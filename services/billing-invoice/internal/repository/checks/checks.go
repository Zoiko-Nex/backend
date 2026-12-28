// Package checks asks other services a yes-or-no question before billing moves
// money, as this service's own platform account.
package checks

import (
	"context"
	"fmt"
	"net/http"

	"github.com/zoiko/zoikonex/packages/platform/serviceclient"
)

// Disputes asks dunning-collections-disputes whether a bill is disputed.
type Disputes struct{ Client *serviceclient.Client }

func (c Disputes) Open(ctx context.Context, tenantID, invoiceID string) (bool, error) {
	return ask(ctx, c.Client, tenantID, "/v1/open-dispute-checks", "invoice_id", invoiceID, "open")
}

// Periods asks finance-fabric-ledger whether a month of the books is closed.
type Periods struct{ Client *serviceclient.Client }

func (c Periods) Closed(ctx context.Context, tenantID, period string) (bool, error) {
	return ask(ctx, c.Client, tenantID, "/v1/closed-period-checks", "period", period, "closed")
}

func ask(ctx context.Context, c *serviceclient.Client, tenantID, path, about, value, field string) (bool, error) {
	var a map[string]*bool
	if err := c.Do(ctx, http.MethodPost, tenantID, path, map[string]string{about: value}, &a); err != nil {
		return false, err
	}
	// An answer without the field is not a "no".
	if a[field] == nil {
		return false, fmt.Errorf("no answer from %s", path)
	}
	return *a[field], nil
}
