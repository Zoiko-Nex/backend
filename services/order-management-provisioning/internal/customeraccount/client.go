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
)

var (
	ErrNotOwned          = errors.New("customer or account is not owned by the authenticated tenant")
	ErrLookupUnavailable = errors.New("customer/account ownership could not be established")
)

type OwnershipValidator interface {
	ValidateOwnership(ctx context.Context, tenantID, customerID, accountID string) error
}

type bearerTokenKey struct{}
type verifiedTenantKey struct{}

func WithBearerToken(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, bearerTokenKey{}, strings.TrimSpace(token))
}

func WithVerifiedTenantID(ctx context.Context, tenantID string) context.Context {
	return context.WithValue(ctx, verifiedTenantKey{}, normalizeTenantID(tenantID))
}

func bearerToken(ctx context.Context) string {
	token, _ := ctx.Value(bearerTokenKey{}).(string)
	return token
}

func verifiedTenantID(ctx context.Context) string {
	tenantID, _ := ctx.Value(verifiedTenantKey{}).(string)
	return tenantID
}

// BearerToken returns the caller's verified bearer token bound by the
// delivery layer, or "". Other clients that forward the caller's own token to
// a peer service (the catalogue sellability check, issue #226) use it.
func BearerToken(ctx context.Context) string { return bearerToken(ctx) }

// VerifiedTenantID returns the tenant of the caller's verified token, or "".
func VerifiedTenantID(ctx context.Context) string { return verifiedTenantID(ctx) }

func normalizeTenantID(tenantID string) string {
	return strings.TrimPrefix(tenantID, "ten_")
}

// HTTPClient calls the existing customer-account GET endpoints. Their auth
// middleware derives the tenant from the verified bearer token. The tenant
// supplied by OMP is checked against the verified claim and is never sent as
// request data or a tenant header.
type HTTPClient struct {
	baseURL string
	client  *http.Client
}

func NewHTTPClient(baseURL string, client *http.Client) *HTTPClient {
	if client == nil {
		client = &http.Client{
			Timeout: 3 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	return &HTTPClient{baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"), client: client}
}

func (c *HTTPClient) ValidateOwnership(ctx context.Context, tenantID, customerID, accountID string) error {
	if c == nil || c.client == nil || c.baseURL == "" || tenantID == "" || customerID == "" || accountID == "" {
		return ErrLookupUnavailable
	}
	if verifiedTenantID(ctx) == "" || verifiedTenantID(ctx) != normalizeTenantID(tenantID) {
		return ErrNotOwned
	}
	token := bearerToken(ctx)
	if token == "" {
		return ErrLookupUnavailable
	}

	var customer struct {
		ID string `json:"id"`
	}
	if err := c.get(ctx, token, "/v1/customers/"+url.PathEscape(customerID), &customer); err != nil {
		return err
	}
	if customer.ID != customerID {
		return ErrNotOwned
	}

	var account struct {
		ID         string `json:"id"`
		CustomerID string `json:"customer_id"`
	}
	if err := c.get(ctx, token, "/v1/accounts/"+url.PathEscape(accountID), &account); err != nil {
		return err
	}
	if account.ID != accountID || account.CustomerID != customerID {
		return ErrNotOwned
	}
	return nil
}

func (c *HTTPClient) get(ctx context.Context, token, path string, dst any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return fmt.Errorf("%w: build ownership request", ErrLookupUnavailable)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := c.client.Do(request)
	if err != nil {
		return fmt.Errorf("%w: customer-account request failed", ErrLookupUnavailable)
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusNotFound:
		return ErrNotOwned
	case http.StatusOK:
	default:
		return fmt.Errorf("%w: customer-account returned HTTP %d", ErrLookupUnavailable, response.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(dst); err != nil {
		return fmt.Errorf("%w: invalid customer-account response", ErrLookupUnavailable)
	}
	return nil
}

// Account is what this service needs to know of an account.
type Account struct {
	ID                  string `json:"id"`
	CustomerID          string `json:"customer_id"`
	Status              string `json:"status"`
	JurisdictionCode    string `json:"jurisdiction_code"`
	DataResidencyRegion string `json:"data_residency_region"`
}

// GetAccount reads an account of the caller's own tenant and the given brand.
func (c *HTTPClient) GetAccount(ctx context.Context, tenantID, brandID, accountID string) (*Account, error) {
	if c == nil || c.client == nil || c.baseURL == "" || tenantID == "" || brandID == "" || accountID == "" || bearerToken(ctx) == "" {
		return nil, ErrLookupUnavailable
	}
	if verifiedTenantID(ctx) != normalizeTenantID(tenantID) {
		return nil, ErrNotOwned
	}
	var a Account
	if err := c.get(ctx, bearerToken(ctx), "/v1/accounts/"+url.PathEscape(accountID)+"?brand_id="+url.QueryEscape(brandID), &a); err != nil {
		return nil, err
	}
	if a.ID != accountID || a.CustomerID == "" {
		return nil, ErrNotOwned
	}
	return &a, nil
}
