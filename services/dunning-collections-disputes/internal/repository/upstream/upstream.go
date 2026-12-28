// Package upstream asks billing, fraud-risk and customer-account what the
// missed-payment schedule needs, as this service's own platform account.
package upstream

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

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

// Notices asks customer-account to email the customer.
type Notices struct{ Client *serviceclient.Client }

func (n Notices) Send(ctx context.Context, c *dom.Case, m dom.Notice) (dom.NoticeAnswer, error) {
	facts := map[string]any{"invoice_number": c.InvoiceNumber, "amount_due_minor_units": c.Outstanding, "currency_code": c.CurrencyCode}
	if m.SuspendOn != nil {
		facts["suspend_on"] = m.SuspendOn.Format(time.DateOnly)
	}
	if m.CancelOn != nil {
		facts["cancel_on"] = m.CancelOn.Format(time.DateOnly)
	}
	var a struct {
		MessageID  string     `json:"message_id"`
		Status     string     `json:"status"`
		Reason     string     `json:"reason"`
		AcceptedAt *time.Time `json:"accepted_at"`
	}
	err := n.Client.Do(ctx, http.MethodPost, c.TenantID, "/v1/message-requests", map[string]any{"brand_id": c.BrandID,
		"account_id": c.AccountID, "kind": m.Kind, "reference": m.Reference, "facts": facts}, &a)
	if err == nil && (a.MessageID == "" || a.Status == "") {
		err = errors.New("no answer from /v1/message-requests")
	}
	return dom.NoticeAnswer(a), err
}
