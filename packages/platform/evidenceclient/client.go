// Package evidenceclient provides a gRPC/HTTP client interface for the Evidence Ledger service.
//
// Every financial and compliance event in ZoikoNex must call the Evidence Ledger
// before publishing to the outbox (ZN-ADR-012). The evidence_id returned must be
// stored on the domain record.
//
// Usage (in usecase layer, within a transaction):
//
//	resp, err := evidenceclient.Append(ctx, &evidenceclient.AppendRequest{
//	    AggregateType:   "Invoice",
//	    AggregateID:     invoice.InvoiceID,
//	    ProducerService: "billing-invoice",
//	    OccurredAt:      invoice.IssuedAt,
//	    Payload:         invoicePayload,
//	})
//	if err != nil { return err }
//	invoice.EvidenceID = resp.EvidenceID
package evidenceclient

import (
	"context"
	"time"
)

// AppendRequest is the payload for appending a new evidence record.
type AppendRequest struct {
	// AggregateType identifies the domain entity. e.g. "Invoice", "Payment", "RatedCharge".
	AggregateType string `json:"aggregate_type"`

	// AggregateID is the UUID of the aggregate instance.
	AggregateID string `json:"aggregate_id"`

	// ProducerService is the calling service directory name. e.g. "billing-invoice".
	ProducerService string `json:"producer_service"`

	// EventID is the event_id of the triggering event (optional).
	EventID string `json:"event_id,omitempty"`

	// OccurredAt is when the domain event occurred (not when the evidence is recorded).
	OccurredAt time.Time `json:"occurred_at"`

	// JurisdictionCode for this record (optional).
	JurisdictionCode string `json:"jurisdiction_code,omitempty"`

	// PolicyVersionID of the policy governing this action (optional).
	PolicyVersionID string `json:"policy_version_id,omitempty"`

	// Payload is the canonical event payload to be hashed and chained.
	// Must be serialisable to canonical JSON (RFC 8785).
	Payload interface{} `json:"payload"`

	// CorrelationID from the request context.
	CorrelationID string `json:"correlation_id,omitempty"`

	// CausationID from the request context.
	CausationID string `json:"causation_id,omitempty"`

	// TenantID (mandatory).
	TenantID string `json:"tenant_id"`

	// BrandID (optional).
	BrandID string `json:"brand_id,omitempty"`

	// DataResidencyRegion for routing to the correct Evidence Ledger shard (ZN-ADR-007).
	DataResidencyRegion string `json:"data_residency_region"`
}

// AppendResponse is returned after a successful evidence append.
type AppendResponse struct {
	// EvidenceID is the UUID of the new evidence record. Store this on the domain record.
	EvidenceID string `json:"evidence_id"`

	// ChainSequence is the monotonic sequence number assigned to this record.
	ChainSequence int64 `json:"chain_sequence"`

	// PayloadHash is the SHA-256 hex digest of the canonical payload.
	PayloadHash string `json:"payload_hash"`

	// RecordedAt is when the evidence was recorded.
	RecordedAt time.Time `json:"recorded_at"`
}

// VerifyResponse is returned from a single-record verification.
type VerifyResponse struct {
	EvidenceID string `json:"evidence_id"`
	// Valid is true when hash, chain, and signature all verify correctly.
	Valid            bool   `json:"valid"`
	HashValid        bool   `json:"hash_valid"`
	ChainValid       bool   `json:"chain_valid"`
	SignatureValid   bool   `json:"signature_valid"`
	FailureReason    string `json:"failure_reason,omitempty"`
}

// Client defines the Evidence Ledger client interface.
// Implementations: HTTPClient (production REST), GRPCClient (planned), MockClient (tests).
type Client interface {
	// Append records a new evidence entry. Returns the evidence_id to store on the aggregate.
	// This MUST be called before writing the outbox event.
	Append(ctx context.Context, req *AppendRequest) (*AppendResponse, error)

	// Verify checks the cryptographic integrity of a specific evidence record.
	Verify(ctx context.Context, evidenceID string) (*VerifyResponse, error)
}

// NoOpClient is a no-op implementation for use in development/testing environments
// where the Evidence Ledger service is not running.
// NEVER use in production.
type NoOpClient struct{}

func (c *NoOpClient) Append(_ context.Context, req *AppendRequest) (*AppendResponse, error) {
	return &AppendResponse{
		EvidenceID:    "00000000-0000-0000-0000-000000000000",
		ChainSequence: 0,
		PayloadHash:   "noop",
		RecordedAt:    time.Now().UTC(),
	}, nil
}

func (c *NoOpClient) Verify(_ context.Context, _ string) (*VerifyResponse, error) {
	return &VerifyResponse{
		Valid: true, HashValid: true, ChainValid: true, SignatureValid: true,
	}, nil
}
