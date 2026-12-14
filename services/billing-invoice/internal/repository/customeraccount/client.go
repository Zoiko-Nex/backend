// Package customeraccount reads the account facts billing needs from the
// customer-account service, which owns them.
package customeraccount

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/contextkeys"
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
	return &httpClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		client: &http.Client{
			Timeout: 5 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

// GetAccount reads the account with the caller's own token, so customer-account
// applies the caller's tenant and permissions; billing gains no access of its own.
func (c *httpClient) GetAccount(ctx context.Context, accountID string) (*Account, error) {
	token, ok := contextkeys.BearerToken(ctx)
	if !ok || token == "" {
		return nil, fmt.Errorf("%w: no caller token to present", ErrLookupUnavailable)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/v1/accounts/"+url.PathEscape(accountID), nil)
	if err != nil {
		return nil, fmt.Errorf("%w: build request", ErrLookupUnavailable)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if corr, ok := contextkeys.CorrelationID(ctx); ok && corr != "" {
		req.Header.Set("X-Correlation-Id", corr)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: request failed", ErrLookupUnavailable)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, ErrAccountNotFound
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, fmt.Errorf("%w: customer-account returned HTTP %d", ErrLookupForbidden, resp.StatusCode)
	default:
		return nil, fmt.Errorf("%w: customer-account returned HTTP %d", ErrLookupUnavailable, resp.StatusCode)
	}
	var a Account
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&a); err != nil {
		return nil, fmt.Errorf("%w: invalid response", ErrLookupUnavailable)
	}
	// UUIDs: customer-account matches the path case-insensitively and answers
	// in lower case, so compare the same way.
	if !strings.EqualFold(a.ID, accountID) {
		return nil, ErrAccountNotFound
	}
	return &a, nil
}
