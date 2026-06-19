// Hand-written gRPC service descriptor for the Evidence Ledger service.
// Matches the evidenceclient.Client interface in packages/platform/evidenceclient.
// Service: zoikonex.evidence.v1.EvidenceService
// Port:    50056 (internal gRPC, service-to-service only)
package pb

import (
	"context"
	"time"

	"google.golang.org/grpc"
)

// ── Request / Response messages ───────────────────────────────────────────────

type AppendRequest struct {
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

type AppendResponse struct {
	EvidenceID    string    `protobuf:"bytes,1,opt,name=evidence_id,json=evidenceId,proto3" json:"evidence_id,omitempty"`
	ChainSequence int64     `protobuf:"varint,2,opt,name=chain_sequence,json=chainSequence,proto3" json:"chain_sequence,omitempty"`
	PayloadHash   string    `protobuf:"bytes,3,opt,name=payload_hash,json=payloadHash,proto3" json:"payload_hash,omitempty"`
	RecordedAt    time.Time `protobuf:"bytes,4,opt,name=recorded_at,json=recordedAt,proto3" json:"recorded_at,omitempty"`
}

type VerifyRequest struct {
	TenantID   string `protobuf:"bytes,1,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	EvidenceID string `protobuf:"bytes,2,opt,name=evidence_id,json=evidenceId,proto3" json:"evidence_id,omitempty"`
}

type VerifyResponse struct {
	EvidenceID     string `protobuf:"bytes,1,opt,name=evidence_id,json=evidenceId,proto3" json:"evidence_id,omitempty"`
	ChainSequence  int64  `protobuf:"varint,2,opt,name=chain_sequence,json=chainSequence,proto3" json:"chain_sequence,omitempty"`
	Valid          bool   `protobuf:"varint,3,opt,name=valid,proto3" json:"valid,omitempty"`
	HashValid      bool   `protobuf:"varint,4,opt,name=hash_valid,json=hashValid,proto3" json:"hash_valid,omitempty"`
	ChainValid     bool   `protobuf:"varint,5,opt,name=chain_valid,json=chainValid,proto3" json:"chain_valid,omitempty"`
	SignatureValid bool   `protobuf:"varint,6,opt,name=signature_valid,json=signatureValid,proto3" json:"signature_valid,omitempty"`
	FailureReason  string `protobuf:"bytes,7,opt,name=failure_reason,json=failureReason,proto3" json:"failure_reason,omitempty"`
}

// ── Service interface ─────────────────────────────────────────────────────────

// EvidenceServiceServer is the server API for EvidenceService.
type EvidenceServiceServer interface {
	// Append records a new evidence entry. Called by producing services before outbox write (ZN-ADR-012).
	Append(context.Context, *AppendRequest) (*AppendResponse, error)
	// Verify checks the cryptographic integrity of a specific evidence record.
	Verify(context.Context, *VerifyRequest) (*VerifyResponse, error)
}

// RegisterEvidenceServiceServer registers the evidence service implementation with the gRPC server.
func RegisterEvidenceServiceServer(s *grpc.Server, srv EvidenceServiceServer) {
	s.RegisterService(&_EvidenceService_serviceDesc, srv)
}

var _EvidenceService_serviceDesc = grpc.ServiceDesc{
	ServiceName: "zoikonex.evidence.v1.EvidenceService",
	HandlerType: (*EvidenceServiceServer)(nil),
	Methods: []grpc.MethodDesc{
		{
			MethodName: "Append",
			Handler:    _EvidenceService_Append_Handler,
		},
		{
			MethodName: "Verify",
			Handler:    _EvidenceService_Verify_Handler,
		},
	},
	Streams:  []grpc.StreamDesc{},
	Metadata: "proto/zoikonex/evidence.proto",
}

func _EvidenceService_Append_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(AppendRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(EvidenceServiceServer).Append(ctx, in)
	}
	info := &grpc.UnaryServerInfo{
		Server:     srv,
		FullMethod: "/zoikonex.evidence.v1.EvidenceService/Append",
	}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(EvidenceServiceServer).Append(ctx, req.(*AppendRequest))
	}
	return interceptor(ctx, in, info, handler)
}

func _EvidenceService_Verify_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(VerifyRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(EvidenceServiceServer).Verify(ctx, in)
	}
	info := &grpc.UnaryServerInfo{
		Server:     srv,
		FullMethod: "/zoikonex.evidence.v1.EvidenceService/Verify",
	}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(EvidenceServiceServer).Verify(ctx, req.(*VerifyRequest))
	}
	return interceptor(ctx, in, info, handler)
}
