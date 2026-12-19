package risksignal

import (
	"context"
	"errors"
	"time"
)

// ─── Risk Signal Aggregate ──────────────────────────────────────────────────
// Domain 16: Fraud & Risk — Class B (append-mostly)
// Signals are created and never updated. They feed into fraud case scoring.
// AI-generated signals MUST carry model metadata per P1-11 AI governance.

// Domain Errors
var (
	ErrMissingSignalSource  = errors.New("signal source is required")
	ErrMissingSignalType    = errors.New("signal type is required")
	ErrInvalidSignalScore   = errors.New("signal score must be between 0 and 100")
	ErrMissingTenantID      = errors.New("tenant ID is required")
	ErrMissingRawSignal     = errors.New("raw signal data is required")
	ErrAIModelMissingMeta   = errors.New("AI model signals must include model_id, model_version, and model_confidence")
	ErrMissingFailureReason = errors.New("an unscored signal must record why it was not scored")
)

// Scoring status. An UNSCORED signal has no score at all (NULL in the
// database): it must never be read as score 0, which would mean "low risk".
const (
	ScoringStatusScored   = "SCORED"
	ScoringStatusUnscored = "UNSCORED"
)

// ─── Signal Source Constants ────────────────────────────────────────────────

const (
	SourceUsageAnomaly   = "USAGE_ANOMALY"
	SourceVelocityCheck  = "VELOCITY_CHECK"
	SourceAIModel        = "AI_MODEL"
	SourceRuleEngine     = "RULE_ENGINE"
	SourceManual         = "MANUAL"
	SourceExternalFeed   = "EXTERNAL_FEED"
	SourcePaymentPattern = "PAYMENT_PATTERN"
	SourceSIMSwapAlert   = "SIM_SWAP_ALERT"
)

// ValidSources is the set of allowed signal source values.
var ValidSources = map[string]bool{
	SourceUsageAnomaly:   true,
	SourceVelocityCheck:  true,
	SourceAIModel:        true,
	SourceRuleEngine:     true,
	SourceManual:         true,
	SourceExternalFeed:   true,
	SourcePaymentPattern: true,
	SourceSIMSwapAlert:   true,
}

// ─── Risk Signal Struct ─────────────────────────────────────────────────────

// RiskSignal represents a single fraud detection signal.
// Append-only semantics — once created, signals are immutable.
type RiskSignal struct {
	ID                  string `json:"id"`
	FraudCaseID         string `json:"fraud_case_id,omitempty"`
	TenantID            string `json:"tenant_id"`
	DataResidencyRegion string `json:"data_residency_region"`

	SignalSource string `json:"signal_source"`
	SignalType   string `json:"signal_type"`
	SignalScore  int    `json:"signal_score"` // meaningless when ScoringStatus is UNSCORED

	// ScoringStatus is SCORED, or UNSCORED when the AI scorer failed or is not
	// configured. Empty is treated as SCORED (signals built before this field).
	ScoringStatus        string `json:"scoring_status"`
	ScoringFailureReason string `json:"scoring_failure_reason,omitempty"`

	// AI guardrail metadata (ZN-ADR AI Guardrail)
	// Every AI-generated signal MUST record these fields.
	ModelID          string  `json:"model_id,omitempty"`
	ModelVersion     string  `json:"model_version,omitempty"`
	ModelConfidence  float64 `json:"model_confidence,omitempty"`
	ModelExplanation string  `json:"model_explanation,omitempty"`

	RawSignal     string `json:"raw_signal"` // JSONB payload
	CorrelationID string `json:"correlation_id,omitempty"`
	EvidenceID    string `json:"evidence_id,omitempty"`

	DetectedAt time.Time `json:"detected_at"`
}

// ─── Validation ─────────────────────────────────────────────────────────────

// Validate checks structural invariants of a RiskSignal.
func (rs *RiskSignal) Validate() error {
	if rs.TenantID == "" {
		return ErrMissingTenantID
	}
	if rs.SignalSource == "" {
		return ErrMissingSignalSource
	}
	if !ValidSources[rs.SignalSource] {
		return errors.New("invalid signal source: " + rs.SignalSource)
	}
	if rs.SignalType == "" {
		return ErrMissingSignalType
	}
	if rs.SignalScore < 0 || rs.SignalScore > 100 {
		return ErrInvalidSignalScore
	}
	if rs.RawSignal == "" {
		return ErrMissingRawSignal
	}

	if !rs.IsScored() {
		if rs.ScoringFailureReason == "" {
			return ErrMissingFailureReason
		}
		return nil
	}

	// AI guardrail: AI_MODEL signals must have model metadata
	if rs.SignalSource == SourceAIModel {
		if rs.ModelID == "" || rs.ModelVersion == "" || rs.ModelConfidence == 0 {
			return ErrAIModelMissingMeta
		}
	}

	return nil
}

// NewRiskSignal creates and validates a new RiskSignal.
func NewRiskSignal(id, tenantID, caseID, source, signalType string, score int, rawSignal string) (*RiskSignal, error) {
	rs := &RiskSignal{
		ID:                  id,
		FraudCaseID:         caseID,
		TenantID:            tenantID,
		SignalSource:        source,
		SignalType:          signalType,
		SignalScore:         score,
		RawSignal:           rawSignal,
		DetectedAt:          time.Now().UTC(),
		DataResidencyRegion: "us-east-1",
	}

	if err := rs.Validate(); err != nil {
		return nil, err
	}

	return rs, nil
}

// NewAIRiskSignal creates an AI-sourced RiskSignal with its model metadata
// attached before validation runs, satisfying the AI guardrail check in
// Validate (an AI_MODEL-sourced signal must never validate without metadata
// already present — see ScoreAndIngest in the usecase layer for the caller).
func NewAIRiskSignal(id, tenantID, caseID, signalType string, score int, rawSignal, modelID, modelVersion string, modelConfidence float64, modelExplanation string) (*RiskSignal, error) {
	rs := &RiskSignal{
		ID:                  id,
		FraudCaseID:         caseID,
		TenantID:            tenantID,
		SignalSource:        SourceAIModel,
		SignalType:          signalType,
		SignalScore:         score,
		RawSignal:           rawSignal,
		DetectedAt:          time.Now().UTC(),
		DataResidencyRegion: "us-east-1",
	}
	rs.WithAIMetadata(modelID, modelVersion, modelConfidence, modelExplanation)

	if err := rs.Validate(); err != nil {
		return nil, err
	}

	return rs, nil
}

// NewUnscoredRiskSignal records an event the AI scorer could not score. It
// carries no score and no model metadata, only the reason, so it is never
// mistaken for a model verdict or an analyst decision.
func NewUnscoredRiskSignal(id, tenantID, caseID, signalType, rawSignal, reason string) (*RiskSignal, error) {
	rs := &RiskSignal{
		ID:                   id,
		FraudCaseID:          caseID,
		TenantID:             tenantID,
		SignalSource:         SourceAIModel,
		SignalType:           signalType,
		ScoringStatus:        ScoringStatusUnscored,
		ScoringFailureReason: reason,
		RawSignal:            rawSignal,
		DetectedAt:           time.Now().UTC(),
		DataResidencyRegion:  "us-east-1",
	}
	if err := rs.Validate(); err != nil {
		return nil, err
	}
	return rs, nil
}

// IsScored reports whether SignalScore holds a real score.
func (rs *RiskSignal) IsScored() bool {
	return rs.ScoringStatus != ScoringStatusUnscored
}

// WithAIMetadata attaches AI model metadata to the signal.
func (rs *RiskSignal) WithAIMetadata(modelID, modelVersion string, confidence float64, explanation string) {
	rs.ModelID = modelID
	rs.ModelVersion = modelVersion
	rs.ModelConfidence = confidence
	rs.ModelExplanation = explanation
}

// ─── Aggregate Score Calculation ────────────────────────────────────────────

// AggregateScore computes a weighted aggregate risk score from multiple signals.
// Uses recency-weighted averaging: more recent signals have higher weight.
// Unscored signals carry no score and are left out.
func AggregateScore(all []RiskSignal) int {
	signals := make([]RiskSignal, 0, len(all))
	for _, s := range all {
		if s.IsScored() {
			signals = append(signals, s)
		}
	}
	if len(signals) == 0 {
		return 0
	}

	// Simple max-biased weighted average
	var totalWeight float64
	var weightedSum float64
	maxScore := 0

	for i, s := range signals {
		// More recent signals (higher index) get more weight
		weight := float64(i+1) / float64(len(signals))
		totalWeight += weight
		weightedSum += float64(s.SignalScore) * weight

		if s.SignalScore > maxScore {
			maxScore = s.SignalScore
		}
	}

	avgScore := int(weightedSum / totalWeight)

	// Blend between weighted average and max score (60/40 bias toward max)
	blended := int(float64(avgScore)*0.4 + float64(maxScore)*0.6)

	if blended > 100 {
		return 100
	}
	if blended < 0 {
		return 0
	}

	return blended
}

// ─── Repository Interface ───────────────────────────────────────────────────

// RiskSignalRepository defines persistence operations for RiskSignal records.
type RiskSignalRepository interface {
	Create(ctx context.Context, signal *RiskSignal) error
	ListByCaseID(ctx context.Context, caseID string, limit int) ([]RiskSignal, error)
	ListByTenant(ctx context.Context, tenantID string, limit int, cursor string) ([]RiskSignal, string, error)
	CountByCaseID(ctx context.Context, caseID string) (int, error)
}
