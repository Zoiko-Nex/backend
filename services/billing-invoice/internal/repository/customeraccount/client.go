// Package customeraccount reads the account facts billing needs from the
// customer-account service, which owns them.
package customeraccount

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/zoiko/zoikonex/services/billing-invoice/internal/repository/upstream"
)

var (
	// ErrAccountNotFound: the account does not exist in the caller's tenant.
	ErrAccountNotFound = errors.New("account not found")
	// ErrLookupUnavailable: customer-account could not be asked or did not answer usably.
	ErrLookupUnavailable = errors.New("customer-account lookup unavailable")
	// ErrLookupForbidden: customer-account refused the caller's token (401/403).
	// The lookup runs with the caller's own token, so the caller also needs read
	// access to customer accounts. A permission problem, not an outage.
	ErrLookupForbidden = errors.New("the caller may not read this customer account")
)

// Account is the part of a customer-account account that billing uses.
type Account struct {
	ID                  string `json:"id"`
	CustomerID          string `json:"customer_id"`
	JurisdictionCode    string `json:"jurisdiction_code"`
	DataResidencyRegion string `json:"data_residency_region"`
}

type Client interface {
	GetAccount(ctx context.Context, accountID string) (*Account, error)
}

type httpClient struct {
	baseURL string
	client  *http.Client
}

func NewHTTPClient(baseURL string) Client {
	return &httpClient{baseURL: strings.TrimRight(baseURL, "/"), client: upstream.NewClient()}
}

// GetAccount reads the account with the caller's own token, so customer-account
// applies the caller's tenant and permissions; billing gains no access of its own.
func (c *httpClient) GetAccount(ctx context.Context, accountID string) (*Account, error) {
	var a Account
	status, err := upstream.Get(ctx, c.client, c.baseURL+"/v1/accounts/"+url.PathEscape(accountID), &a)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrLookupUnavailable, err)
	}
	switch status {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, ErrAccountNotFound
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, fmt.Errorf("%w: customer-account returned HTTP %d", ErrLookupForbidden, status)
	default:
		return nil, fmt.Errorf("%w: customer-account returned HTTP %d", ErrLookupUnavailable, status)
	}
	// UUIDs: customer-account matches the path case-insensitively and answers
	// in lower case, so compare the same way.
	if !strings.EqualFold(a.ID, accountID) {
		return nil, ErrAccountNotFound
	}
	return &a, nil
}
