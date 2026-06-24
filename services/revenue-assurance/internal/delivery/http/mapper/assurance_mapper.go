package mapper

import (
	"zoikonex/revenue-assurance/internal/delivery/http/dto"
	"zoikonex/revenue-assurance/internal/domain/leakage"
	"zoikonex/revenue-assurance/internal/domain/reconciliation"
	"zoikonex/revenue-assurance/internal/domain/rule"
)

func MapToReconciliationResponse(r *reconciliation.ReconciliationRun) *dto.ReconciliationRunResponse {
	if r == nil {
		return nil
	}
	return &dto.ReconciliationRunResponse{
		ID:                r.ID,
		RunType:           r.RunType,
		Status:            r.Status,
		PeriodStart:       r.PeriodStart,
		PeriodEnd:         r.PeriodEnd,
		RecordsChecked:    r.RecordsChecked,
		RecordsMatched:    r.RecordsMatched,
		RecordsMismatched: r.RecordsMismatched,
		RecordsMissing:    r.RecordsMissing,
		LeakageCases:      r.LeakageCasesOpened,
		StartedAt:         r.StartedAt,
		CompletedAt:       r.CompletedAt,
	}
}

func MapToReconciliationList(runs []reconciliation.ReconciliationRun) []*dto.ReconciliationRunResponse {
	res := make([]*dto.ReconciliationRunResponse, len(runs))
	for i := range runs {
		res[i] = MapToReconciliationResponse(&runs[i])
	}
	return res
}

func MapToLeakageResponse(lc *leakage.LeakageCase) *dto.LeakageCaseResponse {
	if lc == nil {
		return nil
	}
	return &dto.LeakageCaseResponse{
		ID:                      lc.ID,
		RunID:                   lc.RunID,
		LeakageType:             lc.LeakageType,
		Severity:                lc.Severity,
		Status:                  lc.Status,
		SourceAggregateType:     lc.SourceAggregateType,
		SourceAggregateID:       lc.SourceAggregateID,
		Description:             lc.Description,
		LeakageAmountMinorUnits: lc.LeakageAmountMinorUnits,
		CurrencyCode:            lc.CurrencyCode,
		ResolutionNotes:         lc.ResolutionNotes,
		AssignedTo:              lc.AssignedTo,
		DetectedAt:              lc.DetectedAt,
		ResolvedAt:              lc.ResolvedAt,
	}
}

func MapToLeakageList(cases []leakage.LeakageCase) []*dto.LeakageCaseResponse {
	res := make([]*dto.LeakageCaseResponse, len(cases))
	for i := range cases {
		res[i] = MapToLeakageResponse(&cases[i])
	}
	return res
}

func MapToRuleResponse(r *rule.AssuranceRule) *dto.AssuranceRuleResponse {
	if r == nil {
		return nil
	}
	return &dto.AssuranceRuleResponse{
		ID:                r.ID,
		Name:              r.Name,
		Description:       r.Description,
		RuleType:          r.RuleType,
		Status:            r.Status,
		ConfigJSON:        r.ConfigJSON,
		ApplicableRunType: r.ApplicableRunType,
		CreatedAt:         r.CreatedAt,
		UpdatedAt:         r.UpdatedAt,
	}
}

func MapToRuleList(rules []rule.AssuranceRule) []*dto.AssuranceRuleResponse {
	res := make([]*dto.AssuranceRuleResponse, len(rules))
	for i := range rules {
		res[i] = MapToRuleResponse(&rules[i])
	}
	return res
}
