// Package evidence defines the Evidence Ledger domain aggregate and its invariants.
//
// The Evidence Ledger is the most security-critical domain in ZoikoNex.
// Every financial or compliance record that requires regulatory defensibility
// MUST be appended here before its outbox event is written.
//
// ADR: ZN-ADR-012 (Evidence Ledger Cryptography)
//
// Class A invariants enforced here:
//  1. Records are APPEND-ONLY. No Update or Delete method exists.
//  2. Each record is linked into a cryptographic hash chain via PreviousHash.
//  3. Each record carries a KMS/HSM signature over the signing input.
//  4. ChainSequence gaps indicate a deleted record — detected by Verify.
package evidence

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

var (
	ErrMissingTenantID        = errors.New("tenant_id is required")
	ErrMissingAggregateType   = errors.New("aggregate_type is required")
	ErrMissingAggregateID     = errors.New("aggregate_id is required")
	ErrMissingProducerService = errors.New("producer_service is required")
	ErrMissingPayload         = errors.New("payload cannot be nil or empty")
	ErrMissingSigningKey      = errors.New("signing_key_id is required")
	ErrChainBreak             = errors.New("chain break detected: chain_sequence gap or previous_hash mismatch")
	ErrPayloadTampered        = errors.New("payload_hash does not match computed hash — record has been tampered")
	ErrSignatureInvalid       = errors.New("signature is invalid — KMS verification failed")
	// ErrSigningKeyUnavailable: the key that signed the record is not loaded,
	// for example an ephemeral dev key lost on restart or a rotated-out key
	// missing from EVIDENCE_TRUSTED_KEYS_DIR. The record cannot be checked; it
	// is not shown to be tampered with.
	ErrSigningKeyUnavailable = errors.New("signing key unavailable: the key that signed this record is not loaded")
	// ErrEventIDConflict is returned when an append reuses an event_id that this
	// producer already recorded for a DIFFERENT fact (another aggregate or a
	// different payload). A genuine retry of the same fact is not an error: it
	// returns the existing record.
	ErrEventIDConflict = errors.New("event_id already recorded by this producer for a different aggregate or payload")
)

// GenesisHash is the previous_hash for the first record in the chain.
// 64 hex zeros represent "no prior record".
const GenesisHash = "0000000000000000000000000000000000000000000000000000000000000000"

// Record is the Evidence Ledger aggregate. It is append-only.
// All fields are set at creation and never modified.
//
// ARCHITECTURE NOTE: No Update() or Delete() method is defined.
// The database trigger `trg_evidence_no_update` and `trg_evidence_no_delete`
// provide belt-and-suspenders enforcement at the database layer.
type Record struct {
	EvidenceID    string
	TenantID      string
	BrandID       string
	ChainSequence int64

	// Source reference
	AggregateType   string
	AggregateID     string
	ProducerService string
	EventID         string

	// Context
	OccurredAt          time.Time
	RecordedAt          time.Time
	JurisdictionCode    string
	DataResidencyRegion string
	CorrelationID       string
	CausationID         string
	PolicyVersionID     string

	// Payload (canonical JSON — keys sorted, no whitespace, RFC 8785)
	PayloadJSON []byte

	// Cryptographic chain fields
	PayloadHash  string // SHA-256 hex of PayloadJSON
	PreviousHash string // PayloadHash of record at ChainSequence-1
	MerkleRoot   string // Populated by the Merkle batch anchor job (nullable)

	// KMS/HSM signature
	SigningKeyID     string
	SigningAlgorithm string
	Signature        string // Base64-encoded signature over signing input

	// Mandatory baseline
	SourceSystem string
	CreatedBy    string
}

// Append creates a new Evidence Record.
//
// Parameters:
//   - id: UUID for the new record (caller-generated)
//   - chainSeq: the next sequence number (from `nextval('evidence.chain_sequence_seq')`)
//   - previousHash: the PayloadHash of the previous record, or GenesisHash for seq=1
//   - payload: the canonical domain event payload (will be RFC 8785 serialised)
//   - signer: a KMSSigner implementation that signs the signing input
//
// Returns the immutable Record. Store it atomically with the outbox in a single transaction.
func Append(
	id, tenantID, brandID string,
	chainSeq int64,
	aggregateType, aggregateID, producerService, eventID string,
	occurredAt time.Time,
	jurisdictionCode, dataResidencyRegion, correlationID, causationID, policyVersionID string,
	payload interface{},
	previousHash string,
	signer Signer,
	createdBy string,
) (*Record, error) {
	if tenantID == "" {
		return nil, ErrMissingTenantID
	}
	if aggregateType == "" {
		return nil, ErrMissingAggregateType
	}
	if aggregateID == "" {
		return nil, ErrMissingAggregateID
	}
	if producerService == "" {
		return nil, ErrMissingProducerService
	}
	if payload == nil {
		return nil, ErrMissingPayload
	}
	if dataResidencyRegion == "" {
		return nil, errors.New("data_residency_region required (ZN-ADR-007)")
	}

	// 1–2. Serialise payload to canonical JSON and hash it.
	payloadJSON, payloadHash, err := CanonicalPayload(payload)
	if err != nil {
		return nil, err
	}

	// 3. Compute signing input.
	// signingInput = payload_hash || "|" || previous_hash || "|" || chain_sequence
	signingInput := fmt.Sprintf("%s|%s|%d", payloadHash, previousHash, chainSeq)

	// 4. Sign with KMS/HSM.
	if signer == nil {
		return nil, ErrMissingSigningKey
	}
	sig, keyID, algo, err := signer.Sign([]byte(signingInput))
	if err != nil {
		return nil, fmt.Errorf("evidence.Append: KMS signing failed: %w", err)
	}

	r := &Record{
		EvidenceID:          id,
		TenantID:            tenantID,
		BrandID:             brandID,
		ChainSequence:       chainSeq,
		AggregateType:       aggregateType,
		AggregateID:         aggregateID,
		ProducerService:     producerService,
		EventID:             eventID,
		OccurredAt:          occurredAt,
		RecordedAt:          time.Now().UTC(),
		JurisdictionCode:    jurisdictionCode,
		DataResidencyRegion: dataResidencyRegion,
		CorrelationID:       correlationID,
		CausationID:         causationID,
		PolicyVersionID:     policyVersionID,
		PayloadJSON:         payloadJSON,
		PayloadHash:         payloadHash,
		PreviousHash:        previousHash,
		SigningKeyID:        keyID,
		SigningAlgorithm:    algo,
		Signature:           sig,
		CreatedBy:           createdBy,
	}

	return r, nil
}

// CanonicalPayload serialises payload exactly as Append stores it and returns
// the bytes with their SHA-256 hex digest. Append and the idempotent-replay
// check both use it, so "same payload" means the same thing in both places.
// Production: use an RFC 8785 (JCS) library. Here: stdlib JSON, which sorts map
// keys.
func CanonicalPayload(payload interface{}) ([]byte, string, error) {
	if payload == nil {
		return nil, "", ErrMissingPayload
	}
	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		return nil, "", fmt.Errorf("evidence.Append: payload serialisation failed: %w", err)
	}
	if len(payloadJSON) == 0 || string(payloadJSON) == "null" {
		return nil, "", ErrMissingPayload
	}
	sum := sha256.Sum256(payloadJSON)
	return payloadJSON, hex.EncodeToString(sum[:]), nil
}

// Verify checks the cryptographic integrity of a single record.
// It does NOT check chain continuity — use VerifyChain for that.
func (r *Record) Verify(signer Signer) error {
	// 1. Recompute payload hash.
	sum := sha256.Sum256(r.PayloadJSON)
	computed := hex.EncodeToString(sum[:])
	if computed != r.PayloadHash {
		return ErrPayloadTampered
	}

	// 2. Recompute and verify signature.
	signingInput := fmt.Sprintf("%s|%s|%d", r.PayloadHash, r.PreviousHash, r.ChainSequence)
	if err := signer.Verify([]byte(signingInput), r.Signature, r.SigningKeyID); err != nil {
		if errors.Is(err, ErrSigningKeyUnavailable) {
			return err
		}
		return fmt.Errorf("%w: %v", ErrSignatureInvalid, err)
	}

	return nil
}

// VerifyChain verifies chain continuity across an ordered slice of records.
// Records MUST be ordered by ChainSequence ascending.
// Returns the first chain break detected.
func VerifyChain(records []*Record) error {
	for i, r := range records {
		if i == 0 {
			if r.ChainSequence == 1 && r.PreviousHash != GenesisHash {
				return fmt.Errorf("%w: record seq=1 must have previous_hash=%s, got %s",
					ErrChainBreak, GenesisHash, r.PreviousHash)
			}
			continue
		}
		prev := records[i-1]
		// Check no sequence gap.
		if r.ChainSequence != prev.ChainSequence+1 {
			return fmt.Errorf("%w: sequence gap between %d and %d",
				ErrChainBreak, prev.ChainSequence, r.ChainSequence)
		}
		// Check hash link.
		if r.PreviousHash != prev.PayloadHash {
			return fmt.Errorf("%w: at seq=%d previous_hash %q does not match seq=%d payload_hash %q",
				ErrChainBreak, r.ChainSequence, r.PreviousHash, prev.ChainSequence, prev.PayloadHash)
		}
	}
	return nil
}

// Signer is the interface to a KMS/HSM signing backend (ZN-ADR-012).
// Production implementation calls AWS KMS or HashiCorp Vault Transit.
type Signer interface {
	// Sign signs the input bytes. Returns (base64Signature, keyID, algorithm, error).
	Sign(input []byte) (signature, keyID, algorithm string, err error)

	// Verify verifies a signature against the input using the given keyID.
	Verify(input []byte, signature, keyID string) error
}
