// Package catalogue asks the Product Catalogue (product-catalogue-commercial)
// whether a product may be sold and provisioned (issue #226).
//
// The catalogue owns sellability. It computes it from the product's recorded
// carrier mapping facts (carrier proof, mapping verification, end-to-end test
// and commercial approval); Order Management only asks, and refuses whenever
// the answer is not an explicit "sellable": true. An unset catalogue URL, a
// catalogue outage, an unknown product, a malformed answer or a missing caller
// token all refuse (fail closed).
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

	"zoikonex/order-management-provisioning/internal/customeraccount"
)

var (
	// ErrNotSellable: the catalogue says the product may not be sold yet.
	ErrNotSellable = errors.New("product is not sellable: its carrier mapping, carrier proof, end-to-end test and commercial approval are not all recorded in the catalogue")
	// ErrNotInCatalogue: the catalogue has no such product for the caller's
	// tenant (another tenant's product is indistinguishable from none).
	ErrNotInCatalogue = errors.New("product is not in the caller's catalogue")
	// ErrSellabilityUnavailable: sellability could not be established, so the
	// product is refused.
	ErrSellabilityUnavailable = errors.New("product sellability could not be established with the catalogue")
	// ErrNotActive (issue #230): the product is sellable but its catalogue
	// status is not ACTIVE, so no new order item may be created for it.
	// Provisioning of an order accepted earlier is not affected.
	ErrNotActive = errors.New("product is not ACTIVE in the catalogue: no new order item may be created for it")
)

// ProductStatusActive is the only catalogue status a new order item accepts.
const ProductStatusActive = "ACTIVE"

// OrderabilityChecker reports whether a NEW order item may be created for a
// product: sellable and ACTIVE (issue #230). It is used only when an order
// item is added; provisioning keeps SellabilityChecker, so an order accepted
// before its product was retired is still provisioned.
type OrderabilityChecker interface {
	CheckOrderable(ctx context.Context, tenantID, productID string) error
}

// SellabilityChecker reports whether a product of the tenant may be sold and
// provisioned. It returns nil only when the catalogue answered sellable.
type SellabilityChecker interface {
	CheckSellable(ctx context.Context, tenantID, productID string) error
}

// HTTPClient calls GET {baseURL}/v1/products/{id}/sellability on the catalogue
// with the caller's own bearer token. The catalogue derives the tenant from
// that token; the tenant OMP is acting for must equal the verified one, and is
// never sent as request data.
type HTTPClient struct {
	baseURL string
	client  *http.Client
}

// NewHTTPClient builds the client. A nil http.Client gets a 3-second timeout
// and no redirects.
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

type sellabilityResponse struct {
	ProductID string `json:"product_id"`
	Status    string `json:"status"`
	Sellable  *bool  `json:"sellable"`
}

func (c *HTTPClient) CheckSellable(ctx context.Context, tenantID, productID string) error {
	_, err := c.sellability(ctx, tenantID, productID)
	return err
}

// CheckOrderable is CheckSellable plus the product's catalogue status, which
// must be ACTIVE (issue #230). A missing status refuses.
func (c *HTTPClient) CheckOrderable(ctx context.Context, tenantID, productID string) error {
	body, err := c.sellability(ctx, tenantID, productID)
	if err != nil {
		return err
	}
	switch strings.TrimSpace(body.Status) {
	case ProductStatusActive:
		return nil
	case "":
		return fmt.Errorf("%w: the catalogue response carries no status", ErrSellabilityUnavailable)
	default:
		return ErrNotActive
	}
}

// sellability asks the catalogue and returns its answer only when the product
// is sellable.
func (c *HTTPClient) sellability(ctx context.Context, tenantID, productID string) (*sellabilityResponse, error) {
	if c == nil || c.client == nil || c.baseURL == "" || strings.TrimSpace(tenantID) == "" || strings.TrimSpace(productID) == "" {
		return nil, ErrSellabilityUnavailable
	}
	verified := customeraccount.VerifiedTenantID(ctx)
	if verified == "" {
		return nil, ErrSellabilityUnavailable
	}
	// The catalogue answers for the token's tenant only. Acting for another
	// tenant (a platform override) cannot be checked, so it is refused.
	if !strings.EqualFold(verified, strings.TrimPrefix(tenantID, "ten_")) {
		return nil, ErrNotInCatalogue
	}
	token := customeraccount.BearerToken(ctx)
	if token == "" {
		return nil, ErrSellabilityUnavailable
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/v1/products/"+url.PathEscape(productID)+"/sellability", nil)
	if err != nil {
		return nil, fmt.Errorf("%w: build request", ErrSellabilityUnavailable)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: catalogue request failed", ErrSellabilityUnavailable)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, ErrNotInCatalogue
	default:
		return nil, fmt.Errorf("%w: catalogue returned HTTP %d", ErrSellabilityUnavailable, resp.StatusCode)
	}
	var body sellabilityResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&body); err != nil {
		return nil, fmt.Errorf("%w: invalid catalogue response", ErrSellabilityUnavailable)
	}
	if body.Sellable == nil || !strings.EqualFold(body.ProductID, productID) {
		return nil, fmt.Errorf("%w: incomplete catalogue response", ErrSellabilityUnavailable)
	}
	if !*body.Sellable {
		return nil, ErrNotSellable
	}
	return &body, nil
}

// Check applies a checker, refusing when none is configured.
func Check(ctx context.Context, c SellabilityChecker, tenantID, productID string) error {
	if c == nil {
		return ErrSellabilityUnavailable
	}
	return c.CheckSellable(ctx, tenantID, productID)
}

// CheckOrder applies the new-order-item check (issue #230): the checker must
// also answer CheckOrderable, or the item is refused.
func CheckOrder(ctx context.Context, c SellabilityChecker, tenantID, productID string) error {
	oc, ok := c.(OrderabilityChecker)
	if c == nil || !ok {
		return ErrSellabilityUnavailable
	}
	return oc.CheckOrderable(ctx, tenantID, productID)
}

// IsRefusal reports whether err is one of this package's refusals.
func IsRefusal(err error) bool {
	return errors.Is(err, ErrNotSellable) || errors.Is(err, ErrNotInCatalogue) || errors.Is(err, ErrSellabilityUnavailable) ||
		errors.Is(err, ErrNotActive)
}

// blockedManualReferences are internal SKUs of the DriverX Voice Boost
// add-ons (issue #226). They are never a carrier plan or billing reference, so
// a route or activation carrying one was supplied by hand and is refused.
var blockedManualReferences = map[string]bool{"DXT0001": true, "DXT0002": true}

// IsBlockedManualReference reports whether v is DXT0001 or DXT0002, ignoring
// case and surrounding space.
func IsBlockedManualReference(v string) bool {
	return blockedManualReferences[strings.ToUpper(strings.TrimSpace(v))]
}
