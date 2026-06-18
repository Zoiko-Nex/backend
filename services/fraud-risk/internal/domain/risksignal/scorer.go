package risksignal

import "context"

// ─── AI Scorer Interface ─────────────────────────────────────────────────────
// Domain 16: Fraud & Risk
//
// AIScorer is the port (interface) through which the fraud-risk domain
// requests an AI risk score for a raw platform event.
//
// The concrete implementation lives in the integration-ecosystem adapter
// layer (delivery/http/scorer_client.go) and is injected at startup.
// The domain never knows which AI provider is used — it only knows this contract.
//
// ZN-ADR Rule #7: AI provider calls must NOT be made directly from
// business domain or usecase packages. The adapter handles that boundary.

// AIScoreRequest is the payload sent to the AI model for scoring.
type AIScoreRequest struct {
	// TenantID scopes the request for multi-tenant isolation.
	TenantID string `json:"tenant_id"`

	// EventType describes the source event category.
	// Examples: "HIGH_USAGE", "SIM_SWAP", "AUTH_FAILURE_BURST", "PAYMENT_ANOMALY"
	EventType string `json:"event_type"`

	// RawPayload is the raw event data extracted from the Kafka message or HTTP call.
	// It is passed as-is to the AI model for feature extraction.
	RawPayload map[string]any `json:"raw_payload"`

	// CorrelationID propagates the request trace across services.
	CorrelationID string `json:"correlation_id"`
}

// AIScoreResponse is what the AI model returns for a scored event.
type AIScoreResponse struct {
	// Score is the fraud risk score between 0 and 100.
	// 0 = no risk, 100 = maximum risk.
	Score int `json:"score"`

	// Confidence is the model's self-reported confidence in its score.
	// Range: 0.0 (no confidence) to 1.0 (fully confident).
	Confidence float64 `json:"confidence"`

	// Explanation is a human-readable reason for the score.
	// Required for auditability — stored in model_explanation column.
	// Example: "High velocity PIN failures followed by new device fingerprint."
	Explanation string `json:"explanation"`

	// ModelID identifies which model produced this score.
	// Example: "fraud-scorer-v2"
	ModelID string `json:"model_id"`

	// ModelVersion identifies the specific version of the model.
	// Example: "2.1.0"
	ModelVersion string `json:"model_version"`

	// SignalType is the signal classification the model assigned.
	// This becomes the signal_type stored in fraud.risk_signals.
	// Example: "SIM_SWAP_ALERT", "PAYMENT_FRAUD_PATTERN", "ACCOUNT_TAKEOVER"
	SignalType string `json:"signal_type"`
}

// AIScorer is the interface the fraud-risk usecase calls to score an event.
// Implementations must be safe for concurrent use.
type AIScorer interface {
	// Score sends a raw event to the AI model and returns a risk assessment.
	// Returns an error if the model is unreachable or returns a non-200 response.
	// Callers should apply a fallback strategy when this returns an error.
	Score(ctx context.Context, req AIScoreRequest) (*AIScoreResponse, error)
}

// NoOpScorer is a fallback scorer used when no AI provider is configured.
// It returns a neutral score of 0 with a canned explanation.
// Used in local development or when AI_SCORER_URL is not set.
type NoOpScorer struct{}

func (n *NoOpScorer) Score(_ context.Context, req AIScoreRequest) (*AIScoreResponse, error) {
	return &AIScoreResponse{
		Score:        0,
		Confidence:   1.0,
		Explanation:  "No AI scorer configured — NoOpScorer returned neutral score.",
		ModelID:      "noop",
		ModelVersion: "0.0.0",
		SignalType:   req.EventType,
	}, nil
}
