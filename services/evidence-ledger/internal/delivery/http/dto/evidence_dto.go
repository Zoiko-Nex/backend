package dto

import (
	"encoding/json"
	"time"
)

// EvidenceResponse redlines internal encryption keys and platform identifiers.
type EvidenceResponse struct {
	EvidenceID       string          `json:"evidence_id"`
	ChainSequence    int64           `json:"chain_sequence"`
	AggregateType    string          `json:"aggregate_type"`
	AggregateID      string          `json:"aggregate_id"`
	ProducerService  string          `json:"producer_service"`
	EventID          string          `json:"event_id"`
	OccurredAt       time.Time       `json:"occurred_at"`
	RecordedAt       time.Time       `json:"recorded_at"`
	JurisdictionCode string          `json:"jurisdiction_code"`
	Payload          json.RawMessage `json:"payload"`
	PayloadHash      string          `json:"payload_hash"`
	PreviousHash     string          `json:"previous_hash"`
	Signature        string          `json:"signature_proof"`
	SigningAlgorithm string          `json:"signing_algorithm"`
}

// VerificationResponse provides a simplified proof of integrity.
type VerificationResponse struct {
	EvidenceID    string    `json:"evidence_id"`
	ChainSequence int64     `json:"chain_sequence"`
	Verified      bool      `json:"verified"`
	Result        string    `json:"result"`
	VerifiedAt    time.Time `json:"verified_at"`
}
