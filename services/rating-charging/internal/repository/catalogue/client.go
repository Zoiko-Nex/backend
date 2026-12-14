// Package catalogue reads products and price rules from
// product-catalogue-commercial, which owns them.
package catalogue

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
	// ErrProductNotFound: the product does not exist in the caller's tenant.
	ErrProductNotFound = errors.New("product not found")
	// ErrLookupUnavailable: the catalogue could not be asked or did not answer usably.
	ErrLookupUnavailable = errors.New("catalogue lookup unavailable")
	// ErrLookupForbidden: the catalogue refused the caller's token (401/403).
	// The lookup runs with the caller's own token, so the caller also needs read
	// access to the catalogue. A permission problem, not an outage.
	ErrLookupForbidden = errors.New("the caller may not read the catalogue")
)

// Product is the part of a catalogue product that rating uses.
type Product struct {
	ID          string `json:"id"`
	TaxCategory string `json:"tax_category"`
}

// PriceRule is the part of a catalogue price rule that rating uses.
type PriceRule struct {
	ID               string     `json:"id"`
	ProductID        string     `json:"product_id"`
	AmountMinorUnits int64      `json:"amount_minor_units"`
	CurrencyCode     string     `json:"currency_code"`
	ChargeStructure  string     `json:"charge_structure"`
	JurisdictionCode string     `json:"jurisdiction_code"`
	EffectiveFrom    time.Time  `json:"effective_from"`
	EffectiveTo      *time.Time `json:"effective_to"`
	UsageUnit        string     `json:"usage_unit"`
	UsageUnitSize    int64      `json:"usage_unit_size"`
}

type Client interface {
	GetProduct(ctx context.Context, productID string) (*Product, error)
	ListPriceRules(ctx context.Context, productID string) ([]PriceRule, error)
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

func (c *httpClient) GetProduct(ctx context.Context, productID string) (*Product, error) {
	var p Product
	if err := c.get(ctx, "/v1/products/"+url.PathEscape(productID), &p); err != nil {
		return nil, err
	}
	// UUIDs: compare the way the catalogue matches the path, ignoring case.
	if !strings.EqualFold(p.ID, productID) {
		return nil, ErrProductNotFound
	}
	return &p, nil
}

func (c *httpClient) ListPriceRules(ctx context.Context, productID string) ([]PriceRule, error) {
	var body struct {
		PriceRules []PriceRule `json:"price_rules"`
	}
	if err := c.get(ctx, "/v1/products/"+url.PathEscape(productID)+"/price-rules", &body); err != nil {
		return nil, err
	}
	return body.PriceRules, nil
}

// get reads with the caller's own token, so the catalogue applies the
// caller's tenant and permissions; rating gains no access of its own.
func (c *httpClient) get(ctx context.Context, path string, dst any) error {
	token, ok := contextkeys.BearerToken(ctx)
	if !ok || token == "" {
		return fmt.Errorf("%w: no caller token to present", ErrLookupUnavailable)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return fmt.Errorf("%w: build request", ErrLookupUnavailable)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if corr, ok := contextkeys.CorrelationID(ctx); ok && corr != "" {
		req.Header.Set("X-Correlation-Id", corr)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: request failed", ErrLookupUnavailable)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return ErrProductNotFound
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("%w: catalogue returned HTTP %d", ErrLookupForbidden, resp.StatusCode)
	default:
		return fmt.Errorf("%w: catalogue returned HTTP %d", ErrLookupUnavailable, resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(dst); err != nil {
		return fmt.Errorf("%w: invalid response", ErrLookupUnavailable)
	}
	return nil
}
