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
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"zoikonex/evidence-ledger/internal/domain/evidence"
)

// TxManager wraps operations in a single Serializable transaction.
type TxManager interface {
	WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error
}

// AppendUseCase appends a new evidence record to the chain.
// Called by the evidence-ledger gRPC handler on behalf of producing services.
type AppendUseCase struct {
	repo   evidence.Repository
	signer evidence.Signer
	txm    TxManager
}

// NewAppendUseCase creates a new AppendUseCase.
func NewAppendUseCase(repo evidence.Repository, signer evidence.Signer, txm TxManager) *AppendUseCase {
	return &AppendUseCase{repo: repo, signer: signer, txm: txm}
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
	CorrelationID       string
	CausationID         string
	Payload             interface{}
}

// AppendOutput is the result of a successful append.
type AppendOutput struct {
	EvidenceID    string
	ChainSequence int64
	PayloadHash   string
	RecordedAt    time.Time
	// Replayed is true when the record already existed for the event_id and
	// was returned instead of appending a new one.
	Replayed bool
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
// Execute appends a new immutable record to the evidence chain.
//
// Steps 1 and 3 run inside a single Serializable transaction so that
// concurrent appends cannot produce a sequence gap or hash-chain break.
func (uc *AppendUseCase) Execute(ctx context.Context, in *AppendInput) (*AppendOutput, error) {
	var out AppendOutput
	err := uc.txm.WithinTransaction(ctx, func(txCtx context.Context) error {
		// 0. Idempotent append (CLAUDE.md P1-4). A producer that retries an
		// append under the same event_id gets the record it already has, so a
		// lost response or a failed local commit cannot produce a second
		// evidence record for one fact. Reusing the event_id for a different
		// fact is refused rather than silently answered with the old record.
		if in.EventID != "" {
			existing, err := uc.repo.GetByEventID(txCtx, in.TenantID, in.ProducerService, in.EventID)
			if err != nil {
				return fmt.Errorf("lookup event_id: %w", err)
			}
			if existing != nil {
				_, hash, err := evidence.CanonicalPayload(in.Payload)
				if err != nil {
					return err
				}
				if existing.AggregateType != in.AggregateType ||
					!strings.EqualFold(existing.AggregateID, in.AggregateID) ||
					existing.PayloadHash != hash {
					return evidence.ErrEventIDConflict
				}
				out = AppendOutput{
					EvidenceID:    existing.EvidenceID,
					ChainSequence: existing.ChainSequence,
					PayloadHash:   existing.PayloadHash,
					RecordedAt:    existing.RecordedAt,
					Replayed:      true,
				}
				return nil
			}
		}

		// 1. Get chain position inside the serialisable tx.
		latestHash, _, err := uc.repo.LatestPayloadHash(txCtx)
		if err != nil {
			return fmt.Errorf("read chain position: %w", err)
		}

		nextSeq, err := uc.repo.NextSequence(txCtx)
		if err != nil {
			return fmt.Errorf("next sequence: %w", err)
		}

		// Note: PostgreSQL sequences are non-transactional (nextval is not rolled back
		// on tx abort), so gaps between chainSeq+1 and nextSeq are normal. Chain
		// integrity is enforced by the previous_hash link, not the sequence counter.

		previousHash := latestHash
		if nextSeq == 1 {
			previousHash = evidence.GenesisHash
		}

		// 2. Build and sign the domain record (outside tx — KMS call can be slow).
		id := uuid.NewString()
		r, err := evidence.Append(
			id, in.TenantID, in.BrandID,
			nextSeq,
			in.AggregateType, in.AggregateID, in.ProducerService, in.EventID,
			in.OccurredAt,
			in.JurisdictionCode, in.DataResidencyRegion, in.CorrelationID, in.CausationID, in.PolicyVersionID,
			in.Payload,
			previousHash,
			uc.signer,
			"evidence-ledger/append",
		)
		if err != nil {
			return fmt.Errorf("domain.Append: %w", err)
		}

		// 3. Persist atomically (DB trigger blocks UPDATE/DELETE).
		if err := uc.repo.Append(txCtx, r); err != nil {
			return fmt.Errorf("repo.Append: %w", err)
		}

		out = AppendOutput{
			EvidenceID:    r.EvidenceID,
			ChainSequence: r.ChainSequence,
			PayloadHash:   r.PayloadHash,
			RecordedAt:    r.RecordedAt,
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("evidence.AppendUseCase.Execute: %w", err)
	}
	return &out, nil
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
	// Result is VALID, TAMPERED, CHAIN_BREAK, SIGNATURE_INVALID or
	// SIGNING_KEY_UNAVAILABLE (the record cannot be checked, which is not
	// evidence of tampering).
	Result        string
	FailureReason string
}

// ResultSigningKeyUnavailable is reported, not logged: the verification log
// records it as SIGNATURE_INVALID with the reason in its detail.
const ResultSigningKeyUnavailable = "SIGNING_KEY_UNAVAILABLE"

// VerifySingle verifies a single evidence record by ID.
func (uc *VerifyUseCase) VerifySingle(ctx context.Context, tenantID, evidenceID string) (*VerifyOutput, error) {
	r, err := uc.repo.GetByID(ctx, tenantID, evidenceID)
	if err != nil {
		return nil, fmt.Errorf("evidence.VerifyUseCase.VerifySingle: %w", err)
	}
	if r == nil {
		return nil, nil // not found — caller handles 404
	}

	out := &VerifyOutput{
		EvidenceID:    r.EvidenceID,
		ChainSequence: r.ChainSequence,
	}

	logResult := "VALID"
	logDetail := ""

	if err := r.Verify(uc.signer); err != nil {
		out.Valid = false
		out.FailureReason = err.Error()
		switch {
		case errors.Is(err, evidence.ErrPayloadTampered):
			out.HashValid = false
			out.SignatureValid = false
			logResult = "TAMPERED"
		case errors.Is(err, evidence.ErrSigningKeyUnavailable):
			out.HashValid = true
			out.SignatureValid = false
			logResult = "SIGNATURE_INVALID"
			out.Result = ResultSigningKeyUnavailable
		case errors.Is(err, evidence.ErrSignatureInvalid):
			out.HashValid = true
			out.SignatureValid = false
			logResult = "SIGNATURE_INVALID"
		}
		logDetail = err.Error()
	} else {
		out.Valid = true
		out.HashValid = true
		out.ChainValid = true
		out.SignatureValid = true
	}
	if out.Result == "" {
		out.Result = logResult
	}

	_ = uc.repo.LogVerification(ctx, &evidence.VerificationLogEntry{
		EvidenceID:        r.EvidenceID,
		TenantID:          tenantID,
		VerifiedByService: "evidence-ledger/http",
		VerificationType:  "SINGLE",
		Result:            logResult,
		ChainFromSeq:      r.ChainSequence,
		ChainToSeq:        r.ChainSequence,
		Detail:            logDetail,
	})

	return out, nil
}

// VerifyChainRange verifies a contiguous range of records scoped to the tenant.
func (uc *VerifyUseCase) VerifyChainRange(ctx context.Context, tenantID string, fromSeq, toSeq int64) (*VerifyOutput, error) {
	records, err := uc.repo.GetChainRange(ctx, tenantID, fromSeq, toSeq)
	if err != nil {
		return nil, fmt.Errorf("evidence.VerifyUseCase.VerifyChainRange: %w", err)
	}

	out := &VerifyOutput{ChainValid: true, HashValid: true, SignatureValid: true}
	logResult := "VALID"
	logDetail := ""

	// Check chain continuity.
	// An empty range stays vacuously valid (existing, tested behaviour).
	switch err := evidence.VerifyChain(records); {
	case err != nil:
		out.ChainValid = false
		out.FailureReason = err.Error()
		logResult = "CHAIN_BREAK"
		logDetail = err.Error()
	default:
		// Check each record's hash and signature. The first failure decides
		// the result; a tampered payload also invalidates its signature.
		for _, r := range records {
			if err := r.Verify(uc.signer); err != nil {
				out.EvidenceID = r.EvidenceID
				out.ChainSequence = r.ChainSequence
				out.FailureReason = fmt.Sprintf("record seq=%d: %v", r.ChainSequence, err)
				out.SignatureValid = false
				if errors.Is(err, evidence.ErrSigningKeyUnavailable) {
					logResult = "SIGNATURE_INVALID"
					out.Result = ResultSigningKeyUnavailable
				} else if errors.Is(err, evidence.ErrSignatureInvalid) {
					logResult = "SIGNATURE_INVALID"
				} else {
					out.HashValid = false
					logResult = "TAMPERED"
				}
				logDetail = out.FailureReason
				break
			}
		}
	}

	// Valid only when every check passed. (This used to be
	// `out.Valid || (out.ChainValid && out.HashValid)`, and HashValid was never
	// cleared, so a range containing a tampered record reported Valid.)
	out.Valid = out.ChainValid && out.HashValid && out.SignatureValid
	if out.Valid {
		if len(records) > 0 {
			last := records[len(records)-1]
			out.EvidenceID = last.EvidenceID
			out.ChainSequence = last.ChainSequence
		}
	}

	if out.Result == "" {
		out.Result = logResult
	}

	evID := ""
	if len(records) > 0 {
		evID = records[0].EvidenceID
	}
	_ = uc.repo.LogVerification(ctx, &evidence.VerificationLogEntry{
		EvidenceID:        evID,
		TenantID:          tenantID,
		VerifiedByService: "evidence-ledger/http",
		VerificationType:  "CHAIN_RANGE",
		Result:            logResult,
		ChainFromSeq:      fromSeq,
		ChainToSeq:        toSeq,
		Detail:            logDetail,
	})

	return out, nil
}

