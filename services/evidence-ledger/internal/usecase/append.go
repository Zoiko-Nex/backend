// Package usecase implements the application use cases for the Evidence Ledger service.
//
// AppendUseCase is the single entry point for all evidence appends.
// VerifyUseCase handles verification requests.
//
// AI GUARDRAIL: No method in this package directly modifies a financial record
// in another service. This service is a write-once, read-often ledger.
package usecase

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/services/evidence-ledger/internal/domain/evidence"
	"github.com/zoiko/zoikonex/packages/platform/contextkeys"
)

// AppendUseCase appends a new evidence record to the chain.
// Called by the evidence-ledger gRPC handler on behalf of producing services.
type AppendUseCase struct {
	repo   evidence.Repository
	signer evidence.Signer
}

// NewAppendUseCase creates a new AppendUseCase.
func NewAppendUseCase(repo evidence.Repository, signer evidence.Signer) *AppendUseCase {
	return &AppendUseCase{repo: repo, signer: signer}
}

// AppendInput is the input DTO for the Append use case.
type AppendInput struct {
	TenantID            string
	BrandID             string
	AggregateType       string
	AggregateID         string
	ProducerService     string
	EventID             string
	OccurredAt          time.Time
	JurisdictionCode    string
	DataResidencyRegion string
	PolicyVersionID     string
	Payload             interface{}
}

// AppendOutput is the result of a successful append.
type AppendOutput struct {
	EvidenceID    string
	ChainSequence int64
	PayloadHash   string
	RecordedAt    time.Time
}

// Execute appends a new immutable record to the evidence chain.
//
// The operation is:
//  1. Get next chain_sequence and latest payload_hash from the repository.
//  2. Build and sign the Record via the domain aggregate.
//  3. Persist via repository.Append (which enforces DB-level immutability).
//
// This entire operation must execute atomically — the repository implementation
// wraps steps 1 and 3 in a single serialisable database transaction.
func (uc *AppendUseCase) Execute(ctx context.Context, in *AppendInput) (*AppendOutput, error) {
	correlationID, _ := ctx.Value(contextkeys.CorrelationIDKey).(string)
	causationID, _ := ctx.Value(contextkeys.CausationIDKey).(string)

	// 1. Get chain position (serialisable read — blocks concurrent appends).
	latestHash, chainSeq, err := uc.repo.LatestPayloadHash(ctx)
	if err != nil {
		return nil, fmt.Errorf("evidence.AppendUseCase: read chain position: %w", err)
	}

	nextSeq, err := uc.repo.NextSequence(ctx)
	if err != nil {
		return nil, fmt.Errorf("evidence.AppendUseCase: next sequence: %w", err)
	}

	// Sanity: nextSeq must equal latestSeq+1 (or 1 for genesis).
	if nextSeq != chainSeq+1 {
		return nil, fmt.Errorf("evidence.AppendUseCase: sequence desync (expected %d, got %d)", chainSeq+1, nextSeq)
	}

	previousHash := latestHash
	if nextSeq == 1 {
		previousHash = evidence.GenesisHash
	}

	// 2. Build and sign the domain record.
	id := uuid.NewString()
	r, err := evidence.Append(
		id, in.TenantID, in.BrandID,
		nextSeq,
		in.AggregateType, in.AggregateID, in.ProducerService, in.EventID,
		in.OccurredAt,
		in.JurisdictionCode, in.DataResidencyRegion, correlationID, causationID, in.PolicyVersionID,
		in.Payload,
		previousHash,
		uc.signer,
		"evidence-ledger/append",
	)
	if err != nil {
		return nil, fmt.Errorf("evidence.AppendUseCase: domain.Append: %w", err)
	}

	// 3. Persist (append-only; DB trigger blocks UPDATE/DELETE).
	if err := uc.repo.Append(ctx, r); err != nil {
		return nil, fmt.Errorf("evidence.AppendUseCase: repo.Append: %w", err)
	}

	return &AppendOutput{
		EvidenceID:    r.EvidenceID,
		ChainSequence: r.ChainSequence,
		PayloadHash:   r.PayloadHash,
		RecordedAt:    r.RecordedAt,
	}, nil
}

// ─── Verify Use Case ─────────────────────────────────────────────────────────

// VerifyUseCase verifies the cryptographic integrity of an evidence record or chain range.
type VerifyUseCase struct {
	repo   evidence.Repository
	signer evidence.Signer
}

// NewVerifyUseCase creates a new VerifyUseCase.
func NewVerifyUseCase(repo evidence.Repository, signer evidence.Signer) *VerifyUseCase {
	return &VerifyUseCase{repo: repo, signer: signer}
}

// VerifyOutput is the result of a verification request.
type VerifyOutput struct {
	EvidenceID     string
	ChainSequence  int64
	Valid          bool
	HashValid      bool
	ChainValid     bool
	SignatureValid bool
	FailureReason  string
}

// VerifySingle verifies a single evidence record by ID.
func (uc *VerifyUseCase) VerifySingle(ctx context.Context, tenantID, evidenceID string) (*VerifyOutput, error) {
	r, err := uc.repo.GetByID(ctx, tenantID, evidenceID)
	if err != nil {
		return nil, fmt.Errorf("evidence.VerifyUseCase.VerifySingle: %w", err)
	}

	out := &VerifyOutput{
		EvidenceID:    r.EvidenceID,
		ChainSequence: r.ChainSequence,
	}

	if err := r.Verify(uc.signer); err != nil {
		out.Valid = false
		out.FailureReason = err.Error()
		switch {
		case err == evidence.ErrPayloadTampered:
			out.HashValid = false
			out.SignatureValid = false
		case err == evidence.ErrSignatureInvalid:
			out.HashValid = true
			out.SignatureValid = false
		}
		return out, nil
	}

	out.Valid = true
	out.HashValid = true
	out.ChainValid = true
	out.SignatureValid = true
	return out, nil
}

// VerifyChainRange verifies a contiguous range of records.
func (uc *VerifyUseCase) VerifyChainRange(ctx context.Context, fromSeq, toSeq int64) (*VerifyOutput, error) {
	records, err := uc.repo.GetChainRange(ctx, fromSeq, toSeq)
	if err != nil {
		return nil, fmt.Errorf("evidence.VerifyUseCase.VerifyChainRange: %w", err)
	}

	out := &VerifyOutput{ChainValid: true, HashValid: true, SignatureValid: true}

	// Check chain continuity.
	if err := evidence.VerifyChain(records); err != nil {
		out.ChainValid = false
		out.Valid = false
		out.FailureReason = err.Error()
		return out, nil
	}
	out.ChainValid = true

	// Check each record's hash and signature.
	for _, r := range records {
		if err := r.Verify(uc.signer); err != nil {
			out.Valid = false
			out.EvidenceID = r.EvidenceID
			out.ChainSequence = r.ChainSequence
			out.FailureReason = fmt.Sprintf("record seq=%d: %v", r.ChainSequence, err)
			return out, nil
		}
	}

	out.Valid = true
	if len(records) > 0 {
		last := records[len(records)-1]
		out.EvidenceID = last.EvidenceID
		out.ChainSequence = last.ChainSequence
	}
	return out, nil
}
