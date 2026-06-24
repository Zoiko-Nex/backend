package mapper

import (
	"zoikonex/dunning-collections-disputes/internal/delivery/http/dto"
	"zoikonex/dunning-collections-disputes/internal/domain/dispute"
	"zoikonex/dunning-collections-disputes/internal/domain/dunningcase"
)

func MapToDunningCaseResponse(dc *dunningcase.DunningCase) dto.DunningCaseResponse {
	if dc == nil {
		return dto.DunningCaseResponse{}
	}
	return dto.DunningCaseResponse{
		ID:                      dc.ID,
		InvoiceID:               dc.InvoiceID,
		CustomerID:              dc.CustomerID,
		AccountID:               dc.AccountID,
		OverdueAmountMinorUnits: dc.OverdueAmountMinorUnits,
		CurrencyCode:            dc.CurrencyCode,
		Status:                  dc.Status,
		RetryCount:              dc.RetryCount,
		LastRetryAt:             dc.LastRetryAt,
		GracePeriodEndsAt:       dc.GracePeriodEndsAt,
		RestrictedAt:            dc.RestrictedAt,
		SuspendedAt:             dc.SuspendedAt,
		CollectionsRef:          dc.CollectionsRef,
		ResolvedAt:              dc.ResolvedAt,
		ResolutionReason:        dc.ResolutionReason,
		CreatedAt:               dc.CreatedAt,
		UpdatedAt:               dc.UpdatedAt,
	}
}

func MapToDunningCaseList(cases []dunningcase.DunningCase) []dto.DunningCaseResponse {
	res := make([]dto.DunningCaseResponse, len(cases))
	for i := range cases {
		res[i] = MapToDunningCaseResponse(&cases[i])
	}
	return res
}

func MapToDisputeResponse(d *dispute.Dispute) dto.DisputeResponse {
	if d == nil {
		return dto.DisputeResponse{}
	}
	return dto.DisputeResponse{
		ID:                       d.ID,
		InvoiceID:                d.InvoiceID,
		CustomerID:               d.CustomerID,
		DunningCaseID:            d.DunningCaseID,
		DisputeReason:            d.DisputeReason,
		Description:              d.Description,
		Status:                   d.Status,
		DisputedAmountMinorUnits: d.DisputedAmountMinorUnits,
		AdjustedAmountMinorUnits: d.AdjustedAmountMinorUnits,
		CurrencyCode:             d.CurrencyCode,
		ResolvedAt:               d.ResolvedAt,
		ClosedAt:                 d.ClosedAt,
		CreatedAt:                d.CreatedAt,
		UpdatedAt:                d.UpdatedAt,
	}
}

func MapToDisputeList(disputes []dispute.Dispute) []dto.DisputeResponse {
	res := make([]dto.DisputeResponse, len(disputes))
	for i := range disputes {
		res[i] = MapToDisputeResponse(&disputes[i])
	}
	return res
}
