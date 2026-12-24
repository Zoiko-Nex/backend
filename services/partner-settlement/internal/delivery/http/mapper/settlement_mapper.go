package mapper

import (
	"zoikonex/partner-settlement/internal/delivery/http/dto"
	"zoikonex/partner-settlement/internal/domain/costline"
	"zoikonex/partner-settlement/internal/domain/dispute"
	"zoikonex/partner-settlement/internal/domain/settlementrun"
)

func MapToCostLineResponse(c *costline.PartnerCostLine) *dto.CostLineResponse {
	if c == nil {
		return nil
	}
	return &dto.CostLineResponse{
		ID:                      c.ID,
		PartnerID:               c.PartnerID,
		PartnerName:             c.PartnerName,
		SettlementType:          c.SettlementType,
		Status:                  c.Status,
		CostAmountMinorUnits:    c.CostAmountMinorUnits,
		RevenueAmountMinorUnits: c.RevenueAmountMinorUnits,
		SharePercentage:         c.SharePercentage,
		CurrencyCode:            c.CurrencyCode,
		SettlementPeriod:        c.SettlementPeriod,
		RecordedAt:              c.RecordedAt,
	}
}

func MapToCostLineList(lines []costline.PartnerCostLine) []*dto.CostLineResponse {
	res := make([]*dto.CostLineResponse, len(lines))
	for i := range lines {
		res[i] = MapToCostLineResponse(&lines[i])
	}
	return res
}

func MapToSettlementRunResponse(s *settlementrun.SettlementRun) *dto.SettlementRunResponse {
	if s == nil {
		return nil
	}
	return &dto.SettlementRunResponse{
		ID:                      s.ID,
		PartnerID:               s.PartnerID,
		PartnerName:             s.PartnerName,
		Status:                  s.Status,
		PeriodStart:             s.PeriodStart,
		PeriodEnd:               s.PeriodEnd,
		TotalCostMinorUnits:     s.TotalCostMinorUnits,
		TotalRevenueMinorUnits:  s.TotalRevenueMinorUnits,
		GrossMarginMinorUnits:   s.GrossMarginMinorUnits(),
		NetSettlementMinorUnits: s.NetSettlementMinorUnits,
		CurrencyCode:            s.CurrencyCode,
		SettlementCurrency:      s.SettlementCurrency,
		CostLineCount:           s.CostLineCount,
		StatementRef:            s.StatementRef,
		CreatedAt:               s.CreatedAt,
	}
}

func MapToSettlementRunList(runs []settlementrun.SettlementRun) []*dto.SettlementRunResponse {
	res := make([]*dto.SettlementRunResponse, len(runs))
	for i := range runs {
		res[i] = MapToSettlementRunResponse(&runs[i])
	}
	return res
}

func MapToDisputeResponse(d *dispute.SettlementDispute) *dto.DisputeResponse {
	if d == nil {
		return nil
	}
	return &dto.DisputeResponse{
		ID:                         d.ID,
		RunID:                      d.RunID,
		PartnerID:                  d.PartnerID,
		Status:                     d.Status,
		Reason:                     d.Reason,
		ResolutionNotes:            d.ResolutionNotes,
		AdjustmentAmountMinorUnits: d.AdjustmentAmountMinorUnits,
		CurrencyCode:               d.CurrencyCode,
		OpenedAt:                   d.OpenedAt,
		ResolvedAt:                 d.ResolvedAt,
	}
}

func MapToDisputeList(disputes []dispute.SettlementDispute) []*dto.DisputeResponse {
	res := make([]*dto.DisputeResponse, len(disputes))
	for i := range disputes {
		res[i] = MapToDisputeResponse(&disputes[i])
	}
	return res
}
