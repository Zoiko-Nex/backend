// Package brandselling asks identity-tenancy whether a brand may make a new
// sale (closure item 40). A brand can choose to stop selling until its
// companies, contacts and terms are complete; identity-tenancy owns that
// choice and the answer. Anything but a clear yes refuses the sale.
package brandselling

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

	"zoikonex/order-management-provisioning/internal/customeraccount"
)

var (
	ErrSetupIncomplete = errors.New("this brand does not sell yet: its setup is not complete")
	ErrBrandNotFound   = errors.New("the brand does not belong to the caller's tenant")
	ErrUnavailable     = errors.New("it could not be checked whether this brand may sell")
)

const jwksPath = "/oauth/v1/jwks"

type Checker interface {
	CheckSelling(ctx context.Context, tenantID, brandID string) error
}

// Client calls identity-tenancy with the caller's own token, which decides the
// tenant.
type Client struct {
	baseURL string
	http    *http.Client
}

// New takes the address of identity-tenancy's signing keys, which every
// service already has, and finds the service from it.
func New(jwksURL string) (*Client, error) {
	base, ok := strings.CutSuffix(strings.TrimSpace(jwksURL), jwksPath)
	if !ok || base == "" {
		return nil, fmt.Errorf("the identity address %q does not end in %s", jwksURL, jwksPath)
	}
	return &Client{baseURL: base, http: &http.Client{Timeout: 3 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func (c *Client) CheckSelling(ctx context.Context, tenantID, brandID string) error {
	token, verified := customeraccount.BearerToken(ctx), customeraccount.VerifiedTenantID(ctx)
	if token == "" || verified == "" || brandID == "" {
		return ErrUnavailable
	}
	if !strings.EqualFold(verified, strings.TrimPrefix(tenantID, "ten_")) {
		return ErrBrandNotFound
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/v1/brands/"+url.PathEscape(brandID)+"/selling", nil)
	if err != nil {
		return fmt.Errorf("%w: build request", ErrUnavailable)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%w: identity request failed", ErrUnavailable)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return ErrBrandNotFound
	default:
		return fmt.Errorf("%w: identity returned HTTP %d", ErrUnavailable, resp.StatusCode)
	}
	var body struct {
		CanSell *bool `json:"can_sell"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&body); err != nil || body.CanSell == nil {
		return fmt.Errorf("%w: invalid identity response", ErrUnavailable)
	}
	if !*body.CanSell {
		return ErrSetupIncomplete
	}
	return nil
}
