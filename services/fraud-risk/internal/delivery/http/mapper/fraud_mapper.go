package mapper

import (
	"zoikonex/fraud-risk/internal/delivery/http/dto"
	"zoikonex/fraud-risk/internal/domain/fraudcase"
	"zoikonex/fraud-risk/internal/domain/fraudrule"
	"zoikonex/fraud-risk/internal/domain/risksignal"
)

// ─── Fraud Case Mapping ──────────────────────────────────────────────────────

func MapToFraudCaseResponse(fc *fraudcase.FraudCase) *dto.FraudCaseResponse {
	if fc == nil {
		return nil
	}

	res := &dto.FraudCaseResponse{
		ID:               fc.ID,
		CountryCode:      fc.CountryCode,
		JurisdictionCode: fc.JurisdictionCode,
		CaseType:         fc.CaseType,
		Status:           fc.Status,
		RiskLevel:        fc.RiskLevel,
		Priority:         fc.Priority,
		Version:          fc.Version,
		DetectedAt:       fc.DetectedAt,
		ResolvedAt:       fc.ResolvedAt,
		CreatedAt:        fc.CreatedAt,
		UpdatedAt:        fc.UpdatedAt,
	}

	// Pointer-hardened fields
	if fc.Description != "" {
		res.Description = &fc.Description
	}
	if fc.AssignedTo != "" {
		res.AssignedTo = &fc.AssignedTo
	}
	res.ReportChannel = fc.ReportChannel
	res.FraudConfirmed = fc.FraudConfirmed
	if fc.ResolutionNotes != "" {
		res.ResolutionNotes = &fc.ResolutionNotes
	}
	if fc.CustomerID != "" {
		res.CustomerID = &fc.CustomerID
	}
	if fc.SubscriberID != "" {
		res.SubscriberID = &fc.SubscriberID
	}
	if fc.AccountID != "" {
		res.AccountID = &fc.AccountID
	}

	return res
}

func MapToFraudCaseList(cases []fraudcase.FraudCase) []*dto.FraudCaseResponse {
	if len(cases) == 0 {
		return []*dto.FraudCaseResponse{}
	}

	res := make([]*dto.FraudCaseResponse, len(cases))
	for i := range cases {
		res[i] = MapToFraudCaseResponse(&cases[i])
	}
	return res
}

// ─── Risk Signal Mapping ─────────────────────────────────────────────────────

func MapToRiskSignalResponse(s *risksignal.RiskSignal) *dto.RiskSignalResponse {
	if s == nil {
		return nil
	}

	res := &dto.RiskSignalResponse{
		ID:           s.ID,
		SignalSource: s.SignalSource,
		SignalType:   s.SignalType,
		DetectedAt:   s.DetectedAt,

		ScoringStatus:        risksignal.ScoringStatusScored,
		ScoringFailureReason: s.ScoringFailureReason,
	}
	if !s.IsScored() {
		res.ScoringStatus = risksignal.ScoringStatusUnscored
	}

	// AI telemetry (Conditional - hidden by default unless scoped)
	// Only mapping confidence if it exists and is non-zero
	if s.ModelConfidence > 0 {
		res.ModelConfidence = &s.ModelConfidence
	}

	return res
}

func MapToRiskSignalList(signals []risksignal.RiskSignal) []*dto.RiskSignalResponse {
	if len(signals) == 0 {
		return []*dto.RiskSignalResponse{}
	}

	res := make([]*dto.RiskSignalResponse, len(signals))
	for i := range signals {
		res[i] = MapToRiskSignalResponse(&signals[i])
	}
	return res
}

// ─── Fraud Rule Mapping ──────────────────────────────────────────────────────

func MapToFraudRuleResponse(r *fraudrule.FraudRule) *dto.FraudRuleResponse {
	if r == nil {
		return nil
	}

	res := &dto.FraudRuleResponse{
		ID:        r.ID,
		Name:      r.Name,
		RuleType:  r.RuleType,
		Status:    r.Status,
		CreatedAt: r.CreatedAt,
		UpdatedAt: r.UpdatedAt,
	}

	if r.Description != "" {
		res.Description = &r.Description
	}

	return res
}

func MapToFraudRuleList(rules []fraudrule.FraudRule) []*dto.FraudRuleResponse {
	if len(rules) == 0 {
		return []*dto.FraudRuleResponse{}
	}

	res := make([]*dto.FraudRuleResponse, len(rules))
	for i := range rules {
		res[i] = MapToFraudRuleResponse(&rules[i])
	}
	return res
}
