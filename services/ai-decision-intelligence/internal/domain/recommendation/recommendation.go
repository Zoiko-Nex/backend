package recommendation

import "time"

// Recommendation represents a governed prediction from the AI engine.
// Following the AI Guardrail, this is a suggestion, not a state change.
type Recommendation struct {
	ID                     string         `json:"id"`
	TenantID               string         `json:"tenant_id"`
	BrandID                string         `json:"brand_id"`
	TargetAggregateType    string         `json:"target_aggregate_type"`
	TargetAggregateID      string         `json:"target_aggregate_id"`
	RecommendedAction      string         `json:"recommended_action"`
	Status                 string         `json:"status"` // DRAFTED, APPLIED, REJECTED
	Metadata               AIMetadata     `json:"ai_metadata"`
	CreatedAt              time.Time      `json:"created_at"`
	UpdatedAt              time.Time      `json:"updated_at"`
}

type AIMetadata struct {
	ModelVersionID        string  `json:"model_version_id"`
	ConfidenceScore       float64 `json:"confidence_score"`
	Explanation           string  `json:"explanation"`
	RiskCategory          string  `json:"risk_category"`
	HumanApprovalRequired bool    `json:"human_approval_required"`
	EvidenceID            string  `json:"evidence_id"`
}
