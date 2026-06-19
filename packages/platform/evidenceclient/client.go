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
	"encoding/json"
	"fmt"
	"time"

	"google.golang.org/grpc"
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

// gRPCClient is a gRPC implementation of the Evidence Ledger client.
type gRPCClient struct {
	conn *grpc.ClientConn
}

// NewGRPCClient creates a new gRPC client for the Evidence Ledger service.
func NewGRPCClient(conn *grpc.ClientConn) Client {
	return &gRPCClient{conn: conn}
}

type pbAppendRequest struct {
	TenantID            string    `protobuf:"bytes,1,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	BrandID             string    `protobuf:"bytes,2,opt,name=brand_id,json=brandId,proto3" json:"brand_id,omitempty"`
	AggregateType       string    `protobuf:"bytes,3,opt,name=aggregate_type,json=aggregateType,proto3" json:"aggregate_type,omitempty"`
	AggregateID         string    `protobuf:"bytes,4,opt,name=aggregate_id,json=aggregateId,proto3" json:"aggregate_id,omitempty"`
	ProducerService     string    `protobuf:"bytes,5,opt,name=producer_service,json=producerService,proto3" json:"producer_service,omitempty"`
	EventID             string    `protobuf:"bytes,6,opt,name=event_id,json=eventId,proto3" json:"event_id,omitempty"`
	OccurredAt          time.Time `protobuf:"bytes,7,opt,name=occurred_at,json=occurredAt,proto3" json:"occurred_at,omitempty"`
	JurisdictionCode    string    `protobuf:"bytes,8,opt,name=jurisdiction_code,json=jurisdictionCode,proto3" json:"jurisdiction_code,omitempty"`
	DataResidencyRegion string    `protobuf:"bytes,9,opt,name=data_residency_region,json=dataResidencyRegion,proto3" json:"data_residency_region,omitempty"`
	PolicyVersionID     string    `protobuf:"bytes,10,opt,name=policy_version_id,json=policyVersionId,proto3" json:"policy_version_id,omitempty"`
	CorrelationID       string    `protobuf:"bytes,11,opt,name=correlation_id,json=correlationId,proto3" json:"correlation_id,omitempty"`
	CausationID         string    `protobuf:"bytes,12,opt,name=causation_id,json=causationId,proto3" json:"causation_id,omitempty"`
	PayloadJSON         string    `protobuf:"bytes,13,opt,name=payload_json,json=payloadJson,proto3" json:"payload_json,omitempty"`
}

type pbAppendResponse struct {
	EvidenceID    string    `protobuf:"bytes,1,opt,name=evidence_id,json=evidenceId,proto3" json:"evidence_id,omitempty"`
	ChainSequence int64     `protobuf:"varint,2,opt,name=chain_sequence,json=chainSequence,proto3" json:"chain_sequence,omitempty"`
	PayloadHash   string    `protobuf:"bytes,3,opt,name=payload_hash,json=payloadHash,proto3" json:"payload_hash,omitempty"`
	RecordedAt    time.Time `protobuf:"bytes,4,opt,name=recorded_at,json=recordedAt,proto3" json:"recorded_at,omitempty"`
}

type pbVerifyRequest struct {
	TenantID   string `protobuf:"bytes,1,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	EvidenceID string `protobuf:"bytes,2,opt,name=evidence_id,json=evidenceId,proto3" json:"evidence_id,omitempty"`
}

type pbVerifyResponse struct {
	EvidenceID     string `protobuf:"bytes,1,opt,name=evidence_id,json=evidenceId,proto3" json:"evidence_id,omitempty"`
	ChainSequence  int64  `protobuf:"varint,2,opt,name=chain_sequence,json=chainSequence,proto3" json:"chain_sequence,omitempty"`
	Valid          bool   `protobuf:"varint,3,opt,name=valid,proto3" json:"valid,omitempty"`
	HashValid      bool   `protobuf:"varint,4,opt,name=hash_valid,json=hashValid,proto3" json:"hash_valid,omitempty"`
	ChainValid     bool   `protobuf:"varint,5,opt,name=chain_valid,json=chainValid,proto3" json:"chain_valid,omitempty"`
	SignatureValid bool   `protobuf:"varint,6,opt,name=signature_valid,json=signatureValid,proto3" json:"signature_valid,omitempty"`
	FailureReason  string `protobuf:"bytes,7,opt,name=failure_reason,json=failureReason,proto3" json:"failure_reason,omitempty"`
}

func (c *gRPCClient) Append(ctx context.Context, req *AppendRequest) (*AppendResponse, error) {
	payloadBytes, err := json.Marshal(req.Payload)
	if err != nil {
		return nil, fmt.Errorf("evidenceclient: marshal payload: %w", err)
	}

	pbReq := &pbAppendRequest{
		TenantID:            req.TenantID,
		BrandID:             req.BrandID,
		AggregateType:       req.AggregateType,
		AggregateID:         req.AggregateID,
		ProducerService:     req.ProducerService,
		EventID:             req.EventID,
		OccurredAt:          req.OccurredAt,
		JurisdictionCode:    req.JurisdictionCode,
		DataResidencyRegion: req.DataResidencyRegion,
		PolicyVersionID:     req.PolicyVersionID,
		CorrelationID:       req.CorrelationID,
		CausationID:         req.CausationID,
		PayloadJSON:         string(payloadBytes),
	}

	pbResp := &pbAppendResponse{}
	err = c.conn.Invoke(ctx, "/zoikonex.evidence.v1.EvidenceService/Append", pbReq, pbResp)
	if err != nil {
		return nil, err
	}

	return &AppendResponse{
		EvidenceID:    pbResp.EvidenceID,
		ChainSequence: pbResp.ChainSequence,
		PayloadHash:   pbResp.PayloadHash,
		RecordedAt:    pbResp.RecordedAt,
	}, nil
}

func (c *gRPCClient) Verify(ctx context.Context, evidenceID string) (*VerifyResponse, error) {
	pbReq := &pbVerifyRequest{
		EvidenceID: evidenceID,
	}

	pbResp := &pbVerifyResponse{}
	err := c.conn.Invoke(ctx, "/zoikonex.evidence.v1.EvidenceService/Verify", pbReq, pbResp)
	if err != nil {
		return nil, err
	}

	return &VerifyResponse{
		EvidenceID:     pbResp.EvidenceID,
		Valid:          pbResp.Valid,
		HashValid:      pbResp.HashValid,
		ChainValid:     pbResp.ChainValid,
		SignatureValid: pbResp.SignatureValid,
		FailureReason:  pbResp.FailureReason,
	}, nil
}
