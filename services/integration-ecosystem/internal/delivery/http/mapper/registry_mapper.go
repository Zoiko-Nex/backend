package mapper

import (
	"zoikonex/integration-ecosystem/internal/delivery/http/dto"
	"zoikonex/integration-ecosystem/internal/domain/capability"
	"zoikonex/integration-ecosystem/internal/domain/invocation"
	"zoikonex/integration-ecosystem/internal/domain/onboarding"
	"zoikonex/integration-ecosystem/internal/domain/resultcode"
)

func MapActivation(a *onboarding.Activation) dto.ActivationResponse {
	out := dto.ActivationResponse{
		ActivationID: a.ActivationID, ConnectorID: a.ConnectorID, Environment: a.Environment,
		MakerIdentity: a.MakerIdentity, MakerAt: a.MakerAt, AdapterVersion: a.AdapterVersion,
		QualificationStatus: a.QualificationStatus, QualificationSuite: a.QualificationSuite,
		QualificationDigest: a.QualificationDigest, QualificationAt: a.QualificationAt,
		ApprovalsComplete: a.ApprovalsComplete, CheckerIdentity: a.CheckerIdentity, CheckedAt: a.CheckedAt,
		State: a.State, RejectReason: a.RejectReason, EvidenceRef: a.EvidenceRef,
		CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt, Version: a.Version,
		QualificationOverride: a.QualificationOverride, CheckerOverride: a.CheckerOverride,
	}
	for _, ap := range a.Approvals {
		out.Approvals = append(out.Approvals, dto.ApprovalResponse{
			ApprovalID: ap.ApprovalID, ActivationID: ap.ActivationID, ApprovalRole: ap.ApprovalRole,
			ApproverIdentity: ap.ApproverIdentity, Decision: ap.Decision, Note: ap.Note,
			EvidenceRef: ap.EvidenceRef, DecidedAt: ap.DecidedAt, Override: ap.Override,
		})
	}
	return out
}

func MapActivations(in []onboarding.Activation) []dto.ActivationResponse {
	out := make([]dto.ActivationResponse, 0, len(in))
	for i := range in {
		out = append(out, MapActivation(&in[i]))
	}
	return out
}

func MapOperation(o *capability.Operation) dto.OperationResponse {
	return dto.OperationResponse{
		OperationID: o.OperationID, ConnectorID: o.ConnectorID, OperationName: o.OperationName,
		HTTPMethod: o.HTTPMethod, PathTemplate: o.PathTemplate, StaticHeaders: o.StaticHeaders,
		TimeoutMs: o.TimeoutMs, IsRetryable: o.IsRetryable, CompletionDeadlineSeconds: o.CompletionDeadlineSeconds,
		CertificationStatus: o.CertificationStatus,
		CertifiedAt:         o.CertifiedAt, CertifiedBy: o.CertifiedBy, Description: o.Description,
		CreatedAt: o.CreatedAt, UpdatedAt: o.UpdatedAt, Version: o.Version,
	}
}

func MapOperations(in []capability.Operation) []dto.OperationResponse {
	out := make([]dto.OperationResponse, 0, len(in))
	for i := range in {
		out = append(out, MapOperation(&in[i]))
	}
	return out
}

func MapInvocations(in []invocation.Record) []dto.InvocationResponse {
	out := make([]dto.InvocationResponse, 0, len(in))
	for _, r := range in {
		out = append(out, dto.InvocationResponse{
			InvocationID: r.InvocationID, ConnectorID: r.ConnectorID, OperationName: r.OperationName,
			ProviderName: r.ProviderName, HTTPMethod: r.HTTPMethod, RequestBytes: r.RequestBytes,
			ResponseStatus: r.ResponseStatus, ResponseBytes: r.ResponseBytes, Attempts: r.Attempts,
			DurationMs: r.DurationMs, Outcome: r.Outcome, ErrorSummary: r.ErrorSummary, DLQID: r.DLQID,
			CreatedAt: r.CreatedAt, ProviderResultCode: r.ProviderResultCode, ProviderResultClass: r.ProviderResultClass,
			ProviderWarningCodes: r.ProviderWarningCodes, ProviderTransactionID: r.ProviderTransactionID, IsUAT: r.IsUAT,
		})
	}
	return out
}

func MapResultCodes(in []resultcode.Entry) []dto.ResultCodeResponse {
	out := make([]dto.ResultCodeResponse, 0, len(in))
	for _, e := range in {
		out = append(out, dto.ResultCodeResponse{
			ResultCodeID: e.ResultCodeID, ConnectorID: e.ConnectorID, Code: e.Code, MessageMatch: e.MessageMatch,
			CodeFamily: e.CodeFamily, Severity: string(e.Severity), Class: string(e.Class),
			ProviderResubmittable: e.ProviderResubmittable, RequiresEscalation: e.RequiresEscalation,
			Message: e.Message, Reason: e.Reason, ActionToFix: e.ActionToFix, SourceDocument: e.SourceDocument,
			SourceVersion: e.SourceVersion, IsActive: e.IsActive, Version: e.Version,
			CreatedAt: e.CreatedAt, CreatedBy: e.CreatedBy, UpdatedAt: e.UpdatedAt, UpdatedBy: e.UpdatedBy,
		})
	}
	return out
}
