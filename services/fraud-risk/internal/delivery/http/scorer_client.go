package http

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"zoikonex/fraud-risk/internal/domain/risksignal"
)

// ─── AI Scorer HTTP Client ──────────────────────────────────────────────────
// ZN-ADR Rule #7: Do not call third-party providers directly from business
// domains. This adapter lives in the delivery layer and is injected into
// the usecase via the AIScorer interface.

// ScorerClient is the concrete implementation of risksignal.AIScorer that
// calls an external AI model endpoint over HTTP.
type ScorerClient struct {
	baseURL    string
	httpClient *http.Client
}

// NewScorerClient creates a new HTTP-based AI scorer adapter.
// baseURL is the root endpoint of the AI scoring service (e.g. "http://ai-model:5000").
func NewScorerClient(baseURL string, timeout time.Duration) *ScorerClient {
	return &ScorerClient{
		baseURL: baseURL,
		httpClient: &http.Client{
			Timeout: timeout,
		},
	}
}

// Score sends a raw event to the external AI model for fraud risk scoring.
// Implements risksignal.AIScorer.
func (c *ScorerClient) Score(ctx context.Context, req risksignal.AIScoreRequest) (*risksignal.AIScoreResponse, error) {
	bodyBytes, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("scorer_client: failed to marshal score request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/score", bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("scorer_client: failed to create HTTP request: %w", err)
	}

	httpReq.Header.Set("Content-Type", "application/json")

	// Propagate ZoikoNex standard context headers to the AI provider
	if req.TenantID != "" {
		httpReq.Header.Set("X-Tenant-Id", req.TenantID)
	}
	if req.CorrelationID != "" {
		httpReq.Header.Set("X-Correlation-Id", req.CorrelationID)
	}

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("scorer_client: AI model request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20)) // 1MB limit
	if err != nil {
		return nil, fmt.Errorf("scorer_client: failed to read response body: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("scorer_client: AI model returned status %d: %s", resp.StatusCode, string(respBody))
	}

	var scoreResp risksignal.AIScoreResponse
	if err := json.Unmarshal(respBody, &scoreResp); err != nil {
		return nil, fmt.Errorf("scorer_client: failed to unmarshal AI score response: %w", err)
	}

	// Validate mandatory response fields
	if scoreResp.ModelID == "" {
		return nil, fmt.Errorf("scorer_client: AI model response missing model_id")
	}
	if scoreResp.Score < 0 || scoreResp.Score > 100 {
		return nil, fmt.Errorf("scorer_client: AI model returned invalid score %d (must be 0-100)", scoreResp.Score)
	}

	return &scoreResp, nil
}
