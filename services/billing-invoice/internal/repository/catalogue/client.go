// Package catalogue reads plan prices from product-catalogue-commercial, which
// owns them. Billing never takes a price from a caller.
package catalogue

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/repository/upstream"
)

type Client struct {
	baseURL string
	client  *http.Client
	now     func() time.Time
}

func NewHTTPClient(baseURL string) *Client {
	return &Client{baseURL: strings.TrimRight(baseURL, "/"), client: upstream.NewClient(), now: time.Now}
}

type product struct {
	ID           string `json:"id"`
	Status       string `json:"status"`
	ProductName  string `json:"product_name"`
	TaxCategory  string `json:"tax_category"`
	CurrencyCode string `json:"currency_code"`
	Sellable     bool   `json:"sellable"`
}

type priceRule struct {
	ID               string     `json:"id"`
	ProductID        string     `json:"product_id"`
	AmountMinorUnits int64      `json:"amount_minor_units"`
	CurrencyCode     string     `json:"currency_code"`
	ChargeStructure  string     `json:"charge_structure"`
	BillingPeriod    string     `json:"billing_period"`
	EffectiveFrom    *time.Time `json:"effective_from"`
	EffectiveTo      *time.Time `json:"effective_to"`
}

// MonthlyPrice reads a plan's recurring monthly price. An inactive product, a
// rule of another product, or one not in force today is refused.
func (c *Client) MonthlyPrice(ctx context.Context, productID, priceRuleID string) (dom.Price, error) {
	var p product
	var r priceRule
	if err := c.get(ctx, "/v1/products/", productID, &p); err != nil {
		return dom.Price{}, err
	}
	if err := c.get(ctx, "/v1/price-rules/", priceRuleID, &r); err != nil {
		return dom.Price{}, err
	}
	now, why := c.now(), ""
	switch {
	case !strings.EqualFold(p.ID, productID) || !strings.EqualFold(r.ID, priceRuleID):
		why = "the catalogue answered with another item"
	case p.Status != "ACTIVE":
		why = "the plan is not active"
	case !p.Sellable:
		why = "the plan is not cleared for sale: its carrier codes, test and approval are not all recorded"
	case !strings.EqualFold(r.ProductID, p.ID):
		why = "the price belongs to another plan"
	case r.ChargeStructure != "RECURRING" || r.BillingPeriod != "MONTHLY":
		why = "the price is not a monthly charge"
	case r.EffectiveFrom != nil && r.EffectiveFrom.After(now), r.EffectiveTo != nil && !r.EffectiveTo.After(now):
		why = "the price is not in force today"
	case r.AmountMinorUnits <= 0 || r.CurrencyCode == "":
		why = "the price has no amount or currency"
	case p.TaxCategory == "":
		why = "the plan has no tax category"
	}
	if why != "" {
		return dom.Price{}, fmt.Errorf("%w: %s", dom.ErrPriceUnusable, why)
	}
	return dom.Price{ProductID: p.ID, PriceRuleID: r.ID, PlanName: p.ProductName, AmountMinorUnits: r.AmountMinorUnits,
		CurrencyCode: r.CurrencyCode, TaxCategory: p.TaxCategory}, nil
}

func (c *Client) get(ctx context.Context, path, id string, out any) error {
	status, err := upstream.Get(ctx, c.client, c.baseURL+path+url.PathEscape(id), out)
	switch {
	case err != nil:
		return fmt.Errorf("%w: %v", dom.ErrCatalogue, err)
	case status == http.StatusNotFound:
		return fmt.Errorf("%w: no such plan or price", dom.ErrPriceUnusable)
	case status != http.StatusOK:
		return fmt.Errorf("%w: it answered HTTP %d", dom.ErrCatalogue, status)
	}
	return nil
}
