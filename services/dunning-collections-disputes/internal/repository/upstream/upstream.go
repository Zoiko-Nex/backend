// Package upstream asks billing, fraud-risk and customer-account what the
// missed-payment schedule needs, as this service's own platform account.
package upstream

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/zoiko/zoikonex/packages/platform/serviceclient"
	dom "zoikonex/dunning-collections-disputes/internal/domain/missedpayment"
)

type Bills struct{ Client *serviceclient.Client }

// Unpaid reads page after page until an empty one, so the list is complete or
// there is an error.
func (b Bills) Unpaid(ctx context.Context, tenantID, brandID, invoiceID string) ([]dom.Bill, error) {
	var all []dom.Bill
	for after := ""; ; {
		q := url.Values{"brand_id": {brandID}}
		if invoiceID != "" {
			q.Set("invoice_id", invoiceID)
		}
		if after != "" {
			q.Set("after", after)
		}
		var page struct {
			Bills *[]dom.Bill `json:"bills"`
		}
		if err := b.Client.Do(ctx, http.MethodGet, tenantID, "/v1/unpaid-bills?"+q.Encode(), nil, &page); err != nil {
			return nil, err
		}
		if page.Bills == nil {
			return nil, errors.New("billing gave no list of bills")
		}
		if len(*page.Bills) == 0 {
			return all, nil
		}
		all = append(all, *page.Bills...)
		after = all[len(all)-1].InvoiceID
	}
}

type Reviews struct{ Fraud, Customers *serviceclient.Client }

func (r Reviews) Held(ctx context.Context, tenantID, accountID, customerID string) (bool, error) {
	about := map[string]string{"account_id": accountID, "customer_id": customerID}
	for _, ask := range []struct {
		c    *serviceclient.Client
		path string
	}{{r.Fraud, "/v1/open-case-checks"}, {r.Customers, "/v1/account-hold-checks"}} {
		// A pointer: an answer without the field is not a "no".
		var answer struct {
			Held *bool `json:"held"`
		}
		if err := ask.c.Do(ctx, http.MethodPost, tenantID, ask.path, about, &answer); err != nil {
			return false, err
		}
		if answer.Held == nil {
			return false, errors.New("no answer from " + ask.path)
		}
		if *answer.Held {
			return true, nil
		}
	}
	return false, nil
}
