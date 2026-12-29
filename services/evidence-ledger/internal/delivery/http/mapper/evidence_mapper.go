package mapper

import (
	"encoding/json"
	"time"
	"zoikonex/evidence-ledger/internal/delivery/http/dto"
	"zoikonex/evidence-ledger/internal/domain/evidence"
	"zoikonex/evidence-ledger/internal/usecase"
)

func MapToEvidenceResponse(r *evidence.Record) *dto.EvidenceResponse {
	if r == nil {
		return nil
	}
	return &dto.EvidenceResponse{
		EvidenceID:       r.EvidenceID,
		ChainSequence:    r.ChainSequence,
		AggregateType:    r.AggregateType,
		AggregateID:      r.AggregateID,
		ProducerService:  r.ProducerService,
		EventID:          r.EventID,
		OccurredAt:       r.OccurredAt,
		RecordedAt:       r.RecordedAt,
		JurisdictionCode: r.JurisdictionCode,
		Payload:          json.RawMessage(r.PayloadJSON),
		PayloadHash:      r.PayloadHash,
		PreviousHash:     r.PreviousHash,
		Signature:        r.Signature,
		SigningAlgorithm: r.SigningAlgorithm,
	}
}

func MapToEvidenceList(records []*evidence.Record) []*dto.EvidenceResponse {
	res := make([]*dto.EvidenceResponse, len(records))
	for i := range records {
		res[i] = MapToEvidenceResponse(records[i])
	}
	return res
}

func MapFromAppendOutput(out *usecase.AppendOutput) *dto.EvidenceResponse {
	if out == nil {
		return nil
	}
	// AppendOutput is limited; return what we have
	return &dto.EvidenceResponse{
		EvidenceID:    out.EvidenceID,
		ChainSequence: out.ChainSequence,
		PayloadHash:   out.PayloadHash,
		RecordedAt:    out.RecordedAt,
	}
}

func MapFromVerifyOutput(out *usecase.VerifyOutput) *dto.VerificationResponse {
	if out == nil {
		return nil
	}
	return &dto.VerificationResponse{
		EvidenceID:    out.EvidenceID,
		ChainSequence: out.ChainSequence,
		Verified:      out.Valid,
		Result:        out.Result,
		VerifiedAt:    time.Now().UTC(),
	}
}
