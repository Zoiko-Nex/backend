package mapper

import (
	"zoikonex/custmr-lfc-kyc/internal/delivery/http/dto"
	"zoikonex/custmr-lfc-kyc/internal/domain/document"
	"zoikonex/custmr-lfc-kyc/internal/domain/kyc"
	"zoikonex/custmr-lfc-kyc/internal/domain/lifecycle"
)

func MapToKYCCaseResponse(k *kyc.KYCCase) *dto.KYCCaseResponse {
	if k == nil {
		return nil
	}
	return &dto.KYCCaseResponse{
		CaseID:            k.CaseID,
		CustomerID:        k.CustomerID,
		Status:            k.Status,
		VerificationLevel: k.VerificationLevel,
		RiskScore:         k.RiskScore,
		RiskLevel:         k.RiskLevel,
		ProviderName:      k.ProviderName,
		RejectionReason:   k.RejectionReason,
		ReviewedBy:        k.ReviewedBy,
		ReviewedAt:        k.ReviewedAt,
		ExpiresAt:         k.ExpiresAt,
		CreatedAt:         k.CreatedAt,
		UpdatedAt:         k.UpdatedAt,
	}
}

func MapToKYCCaseList(cases []*kyc.KYCCase) []*dto.KYCCaseResponse {
	res := make([]*dto.KYCCaseResponse, len(cases))
	for i := range cases {
		res[i] = MapToKYCCaseResponse(cases[i])
	}
	return res
}

func MapToDocumentResponse(d *document.KYCDocument) *dto.KYCDocumentResponse {
	if d == nil {
		return nil
	}
	return &dto.KYCDocumentResponse{
		DocumentID:      d.DocumentID,
		CaseID:          d.CaseID,
		CustomerID:      d.CustomerID,
		DocumentType:    d.DocumentType,
		DocumentNumber:  d.DocumentNumber,
		IssuingCountry:  d.IssuingCountry,
		IssuedAt:        d.IssuedAt,
		ExpiresAt:       d.ExpiresAt,
		MimeType:        d.MimeType,
		FileSizeBytes:   d.FileSizeBytes,
		Status:          d.Status,
		RejectionReason: d.RejectionReason,
		VerifiedAt:      d.VerifiedAt,
		CreatedAt:       d.CreatedAt,
		UpdatedAt:       d.UpdatedAt,
	}
}

func MapToDocumentList(docs []*document.KYCDocument) []*dto.KYCDocumentResponse {
	res := make([]*dto.KYCDocumentResponse, len(docs))
	for i := range docs {
		res[i] = MapToDocumentResponse(docs[i])
	}
	return res
}

func MapToLifecycleEventResponse(e *lifecycle.LifecycleEvent) *dto.LifecycleEventResponse {
	if e == nil {
		return nil
	}
	return &dto.LifecycleEventResponse{
		EventID:    e.EventID,
		CustomerID: e.CustomerID,
		EventType:  e.EventType,
		FromStatus: e.FromStatus,
		ToStatus:   e.ToStatus,
		Actor:      e.Actor,
		Reason:     e.Reason,
		OccurredAt: e.OccurredAt,
	}
}

func MapToLifecycleEventList(events []*lifecycle.LifecycleEvent) []*dto.LifecycleEventResponse {
	res := make([]*dto.LifecycleEventResponse, len(events))
	for i := range events {
		res[i] = MapToLifecycleEventResponse(events[i])
	}
	return res
}
