package mapper

import (
	"zoikonex/reporting-regulatory/internal/delivery/http/dto"
	"zoikonex/reporting-regulatory/internal/domain/export"
)

func MapToExportResponse(e *export.RegulatoryExport) dto.ExportResponse {
	if e == nil {
		return dto.ExportResponse{}
	}
	return dto.ExportResponse{
		ExportID:         e.ExportID,
		JurisdictionCode: e.JurisdictionCode,
		ExportType:       e.ExportType,
		ReportPeriod:     e.ReportPeriod,
		Status:           e.Status,
		SubmittedAt:      e.SubmittedAt,
		SubmittedBy:      e.SubmittedBy,
		FilingReference:  e.FilingReference,
		CreatedAt:        e.CreatedAt,
		UpdatedAt:        e.UpdatedAt,
	}
}

func MapToExportList(exports []*export.RegulatoryExport) []dto.ExportResponse {
	res := make([]dto.ExportResponse, len(exports))
	for i := range exports {
		res[i] = MapToExportResponse(exports[i])
	}
	return res
}
