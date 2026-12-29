package tax

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/contextkeys"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/billing"
)

type DecisionRequest struct {
	AggregateType           string `json:"aggregate_type"`
	AggregateID             string `json:"aggregate_id"`
	JurisdictionCode        string `json:"jurisdiction_code"`
	TaxCategory             string `json:"tax_category"`
	UsageType               string `json:"usage_type"`
	TaxableAmountMinorUnits int64  `json:"taxable_amount_minor_units"`
	CurrencyCode            string `json:"currency_code"`
	CustomerID              string `json:"customer_id,omitempty"`
}

type DecisionResponse struct {
	TaxDecisionID           string            `json:"tax_decision_id"`
	TaxableAmountMinorUnits int64             `json:"taxable_amount_minor_units"`
	TaxAmountMinorUnits     int64             `json:"tax_amount_minor_units"`
	CurrencyCode            string            `json:"currency_code"`
	Breakdown               []billing.TaxPart `json:"tax_breakdown"`
	IsFallback              bool              `json:"is_fallback"`
	ProviderName            string            `json:"provider_name"`
	PolicyVersionID         string            `json:"policy_version_id"`
}

type Client interface {
	DetermineTax(ctx context.Context, req *DecisionRequest) (*DecisionResponse, error)
}

type httpClient struct {
	baseURL    string
	httpClient *http.Client
}

func NewHTTPClient(baseURL string) Client {
	return &httpClient{
		baseURL: baseURL,
		httpClient: &http.Client{
			Timeout: 10 * time.Second,
		},
	}
}

func (c *httpClient) DetermineTax(ctx context.Context, req *DecisionRequest) (*DecisionResponse, error) {
	url := fmt.Sprintf("%s/v1/tax-decisions", c.baseURL)

	bodyBytes, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("taxclient: marshal request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("taxclient: create request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	// Present the caller's identity. Every tax-jurisdiction route except /health
	// is behind AuthMiddleware + RequireScope("tax") + RequireTenantID, and tenant
	// context there comes from the JWT rather than a header — so an unauthenticated
	// call is a 401, not a tax decision. Without this the determination failed on
	// every invoice.
	if token, ok := contextkeys.BearerToken(ctx); ok {
		httpReq.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("taxclient: HTTP post failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		var errEnvelope struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&errEnvelope); err == nil && errEnvelope.Code != "" {
			return nil, fmt.Errorf("taxclient: tax determination failed with code %s: %s", errEnvelope.Code, errEnvelope.Message)
		}
		return nil, fmt.Errorf("taxclient: tax determination failed with HTTP status %d", resp.StatusCode)
	}

	var respBody DecisionResponse
	if err := json.NewDecoder(resp.Body).Decode(&respBody); err != nil {
		return nil, fmt.Errorf("taxclient: decode response: %w", err)
	}

	return &respBody, nil
}

type NoOpClient struct{}

func NewNoOpClient() Client {
	return &NoOpClient{}
}

func (c *NoOpClient) DetermineTax(_ context.Context, req *DecisionRequest) (*DecisionResponse, error) {
	// Simple fallback calculation: e.g. 10% tax in dev
	taxAmount := req.TaxableAmountMinorUnits / 10
	return &DecisionResponse{
		TaxDecisionID:           "00000000-0000-0000-0000-000000000000",
		TaxableAmountMinorUnits: req.TaxableAmountMinorUnits,
		TaxAmountMinorUnits:     taxAmount,
		CurrencyCode:            req.CurrencyCode,
		IsFallback:              true,
		ProviderName:            "NOOP_DEV_FALLBACK",
		PolicyVersionID:         "dev-fallback-v1",
	}, nil
}
