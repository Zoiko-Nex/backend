// Package sources reads the FCC SIM-change figures from the domains that own
// them (backend #196). Each call relays the caller's own bearer token, as
// billing does with tax, so every read is made as the caller, for the
// caller's tenant, with the caller's permissions.
package sources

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

	"zoikonex/reporting-regulatory/internal/usecase/fccmetrics"
)

// Config holds the base URL of each source.
type Config struct {
	CustomerAccountURL string
	IntegrationURL     string
	FraudRiskURL       string
}

// Complete reports whether every source is configured.
func (c Config) Complete() bool {
	return strings.TrimSpace(c.CustomerAccountURL) != "" && strings.TrimSpace(c.IntegrationURL) != "" &&
		strings.TrimSpace(c.FraudRiskURL) != ""
}

// Client implements fccmetrics.Sources over HTTP.
type Client struct {
	cfg    Config
	client *http.Client
}

var _ fccmetrics.Sources = (*Client)(nil)

// New builds the client.
func New(cfg Config, client *http.Client) *Client {
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	trim := func(s string) string { return strings.TrimRight(strings.TrimSpace(s), "/") }
	cfg.CustomerAccountURL, cfg.IntegrationURL, cfg.FraudRiskURL = trim(cfg.CustomerAccountURL), trim(cfg.IntegrationURL), trim(cfg.FraudRiskURL)
	return &Client{cfg: cfg, client: client}
}

func period(from, to time.Time) url.Values {
	return url.Values{"from": {from.UTC().Format(time.RFC3339)}, "to": {to.UTC().Format(time.RFC3339)}}
}

func (c *Client) SIMChangeRequests(ctx context.Context, from, to time.Time) (*fccmetrics.RequestSummary, error) {
	q := period(from, to)
	q.Set("type", "SIM_CHANGE")
	var out fccmetrics.RequestSummary
	return &out, c.get(ctx, c.cfg.CustomerAccountURL+"/v1/protection-requests/summary?"+q.Encode(), &out)
}

func (c *Client) Measures(ctx context.Context, from, to time.Time) ([]fccmetrics.Measure, error) {
	var out struct {
		Data []fccmetrics.Measure `json:"data"`
	}
	if err := c.get(ctx, c.cfg.CustomerAccountURL+"/v1/protection-measures?"+period(from, to).Encode(), &out); err != nil {
		return nil, err
	}
	// The register holds measures for SIM changes, port-outs or both; the
	// SIM-change record lists those that apply to SIM changes.
	kept := []fccmetrics.Measure{}
	for _, m := range out.Data {
		if m.AppliesTo == "SIM_CHANGE" || m.AppliesTo == "BOTH" {
			kept = append(kept, m)
		}
	}
	return kept, nil
}

func (c *Client) SIMChangeOutcomes(ctx context.Context, from, to time.Time) (*fccmetrics.Outcomes, error) {
	var out fccmetrics.Outcomes
	return &out, c.get(ctx, c.cfg.IntegrationURL+"/v1/sim-change-outcomes?"+period(from, to).Encode(), &out)
}

func (c *Client) SIMSwapFraud(ctx context.Context, from, to time.Time) (*fccmetrics.Fraud, error) {
	var out fccmetrics.Fraud
	return &out, c.get(ctx, c.cfg.FraudRiskURL+"/v1/fraud-cases/sim-swap-metrics?"+period(from, to).Encode(), &out)
}

func (c *Client) get(ctx context.Context, target string, out any) error {
	token, ok := contextkeys.BearerToken(ctx)
	if !ok || token == "" {
		return errors.New("no caller token to relay")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered HTTP %d", hostOf(target), resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(out)
}

func hostOf(target string) string {
	if u, err := url.Parse(target); err == nil {
		return u.Host + u.Path
	}
	return "source"
}
