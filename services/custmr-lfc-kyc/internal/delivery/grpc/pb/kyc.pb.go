package pb

import (
	"context"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/runtime/protoimpl"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// ── KYCCase messages ─────────────────────────────────────────────────────────

type OpenKYCCaseRequest struct {
	state         protoimpl.MessageState
	CustomerId        string `protobuf:"bytes,1,opt,name=customer_id" json:"customer_id,omitempty"`
	TenantId          string `protobuf:"bytes,2,opt,name=tenant_id" json:"tenant_id,omitempty"`
	BrandId           string `protobuf:"bytes,3,opt,name=brand_id" json:"brand_id,omitempty"`
	VerificationLevel string `protobuf:"bytes,4,opt,name=verification_level" json:"verification_level,omitempty"`
	CorrelationId     string `protobuf:"bytes,5,opt,name=correlation_id" json:"correlation_id,omitempty"`
	TraceId           string `protobuf:"bytes,6,opt,name=trace_id" json:"trace_id,omitempty"`
}

func (x *OpenKYCCaseRequest) Reset()         {}
func (x *OpenKYCCaseRequest) String() string  { return x.CustomerId }
func (x *OpenKYCCaseRequest) ProtoMessage()  {}

type OpenKYCCaseResponse struct {
	state     protoimpl.MessageState
	CaseId    string                 `protobuf:"bytes,1,opt,name=case_id" json:"case_id,omitempty"`
	Status    string                 `protobuf:"bytes,2,opt,name=status" json:"status,omitempty"`
	CreatedAt *timestamppb.Timestamp `protobuf:"bytes,3,opt,name=created_at" json:"created_at,omitempty"`
}

func (x *OpenKYCCaseResponse) Reset()         {}
func (x *OpenKYCCaseResponse) String() string  { return x.CaseId }
func (x *OpenKYCCaseResponse) ProtoMessage()  {}

type GetKYCCaseRequest struct {
	state    protoimpl.MessageState
	TenantId string `protobuf:"bytes,1,opt,name=tenant_id" json:"tenant_id,omitempty"`
	CaseId   string `protobuf:"bytes,2,opt,name=case_id" json:"case_id,omitempty"`
}

func (x *GetKYCCaseRequest) Reset()         {}
func (x *GetKYCCaseRequest) String() string  { return x.CaseId }
func (x *GetKYCCaseRequest) ProtoMessage()  {}

type GetKYCCaseResponse struct {
	state             protoimpl.MessageState
	CaseId            string                 `protobuf:"bytes,1,opt,name=case_id" json:"case_id,omitempty"`
	CustomerId        string                 `protobuf:"bytes,2,opt,name=customer_id" json:"customer_id,omitempty"`
	TenantId          string                 `protobuf:"bytes,3,opt,name=tenant_id" json:"tenant_id,omitempty"`
	Status            string                 `protobuf:"bytes,4,opt,name=status" json:"status,omitempty"`
	VerificationLevel string                 `protobuf:"bytes,5,opt,name=verification_level" json:"verification_level,omitempty"`
	RiskScore         int32                  `protobuf:"varint,6,opt,name=risk_score" json:"risk_score,omitempty"`
	RiskLevel         string                 `protobuf:"bytes,7,opt,name=risk_level" json:"risk_level,omitempty"`
	ProviderCaseRef   string                 `protobuf:"bytes,8,opt,name=provider_case_ref" json:"provider_case_ref,omitempty"`
	RejectionReason   string                 `protobuf:"bytes,9,opt,name=rejection_reason" json:"rejection_reason,omitempty"`
	CreatedAt         *timestamppb.Timestamp `protobuf:"bytes,10,opt,name=created_at" json:"created_at,omitempty"`
	UpdatedAt         *timestamppb.Timestamp `protobuf:"bytes,11,opt,name=updated_at" json:"updated_at,omitempty"`
}

func (x *GetKYCCaseResponse) Reset()         {}
func (x *GetKYCCaseResponse) String() string  { return x.CaseId }
func (x *GetKYCCaseResponse) ProtoMessage()  {}

type UpdateKYCCaseRequest struct {
	state         protoimpl.MessageState
	TenantId      string `protobuf:"bytes,1,opt,name=tenant_id" json:"tenant_id,omitempty"`
	CaseId        string `protobuf:"bytes,2,opt,name=case_id" json:"case_id,omitempty"`
	Action        string `protobuf:"bytes,3,opt,name=action" json:"action,omitempty"`
	ProviderRef   string `protobuf:"bytes,4,opt,name=provider_ref" json:"provider_ref,omitempty"`
	ProviderName  string `protobuf:"bytes,5,opt,name=provider_name" json:"provider_name,omitempty"`
	ReviewedBy    string `protobuf:"bytes,6,opt,name=reviewed_by" json:"reviewed_by,omitempty"`
	RiskScore     int32  `protobuf:"varint,7,opt,name=risk_score" json:"risk_score,omitempty"`
	RiskLevel     string `protobuf:"bytes,8,opt,name=risk_level" json:"risk_level,omitempty"`
	Reason        string `protobuf:"bytes,9,opt,name=reason" json:"reason,omitempty"`
}

func (x *UpdateKYCCaseRequest) Reset()         {}
func (x *UpdateKYCCaseRequest) String() string  { return x.CaseId }
func (x *UpdateKYCCaseRequest) ProtoMessage()  {}

type UpdateKYCCaseResponse struct {
	state     protoimpl.MessageState
	CaseId    string                 `protobuf:"bytes,1,opt,name=case_id" json:"case_id,omitempty"`
	Status    string                 `protobuf:"bytes,2,opt,name=status" json:"status,omitempty"`
	UpdatedAt *timestamppb.Timestamp `protobuf:"bytes,3,opt,name=updated_at" json:"updated_at,omitempty"`
}

func (x *UpdateKYCCaseResponse) Reset()         {}
func (x *UpdateKYCCaseResponse) String() string  { return x.CaseId }
func (x *UpdateKYCCaseResponse) ProtoMessage()  {}

// ── Document messages ────────────────────────────────────────────────────────

type UploadDocumentRequest struct {
	state         protoimpl.MessageState
	CaseId        string `protobuf:"bytes,1,opt,name=case_id" json:"case_id,omitempty"`
	CustomerId    string `protobuf:"bytes,2,opt,name=customer_id" json:"customer_id,omitempty"`
	TenantId      string `protobuf:"bytes,3,opt,name=tenant_id" json:"tenant_id,omitempty"`
	DocumentType  string `protobuf:"bytes,4,opt,name=document_type" json:"document_type,omitempty"`
	StorageRef    string `protobuf:"bytes,5,opt,name=storage_ref" json:"storage_ref,omitempty"`
	MimeType      string `protobuf:"bytes,6,opt,name=mime_type" json:"mime_type,omitempty"`
	FileSizeBytes int64  `protobuf:"varint,7,opt,name=file_size_bytes" json:"file_size_bytes,omitempty"`
	CorrelationId string `protobuf:"bytes,8,opt,name=correlation_id" json:"correlation_id,omitempty"`
	TraceId       string `protobuf:"bytes,9,opt,name=trace_id" json:"trace_id,omitempty"`
}

func (x *UploadDocumentRequest) Reset()         {}
func (x *UploadDocumentRequest) String() string  { return x.DocumentType }
func (x *UploadDocumentRequest) ProtoMessage()  {}

type UploadDocumentResponse struct {
	state      protoimpl.MessageState
	DocumentId string                 `protobuf:"bytes,1,opt,name=document_id" json:"document_id,omitempty"`
	Status     string                 `protobuf:"bytes,2,opt,name=status" json:"status,omitempty"`
	CreatedAt  *timestamppb.Timestamp `protobuf:"bytes,3,opt,name=created_at" json:"created_at,omitempty"`
}

func (x *UploadDocumentResponse) Reset()         {}
func (x *UploadDocumentResponse) String() string  { return x.DocumentId }
func (x *UploadDocumentResponse) ProtoMessage()  {}

type GetDocumentRequest struct {
	state      protoimpl.MessageState
	TenantId   string `protobuf:"bytes,1,opt,name=tenant_id" json:"tenant_id,omitempty"`
	DocumentId string `protobuf:"bytes,2,opt,name=document_id" json:"document_id,omitempty"`
}

func (x *GetDocumentRequest) Reset()         {}
func (x *GetDocumentRequest) String() string  { return x.DocumentId }
func (x *GetDocumentRequest) ProtoMessage()  {}

type GetDocumentResponse struct {
	state         protoimpl.MessageState
	DocumentId    string                 `protobuf:"bytes,1,opt,name=document_id" json:"document_id,omitempty"`
	CaseId        string                 `protobuf:"bytes,2,opt,name=case_id" json:"case_id,omitempty"`
	CustomerId    string                 `protobuf:"bytes,3,opt,name=customer_id" json:"customer_id,omitempty"`
	DocumentType  string                 `protobuf:"bytes,4,opt,name=document_type" json:"document_type,omitempty"`
	StorageRef    string                 `protobuf:"bytes,5,opt,name=storage_ref" json:"storage_ref,omitempty"`
	Status        string                 `protobuf:"bytes,6,opt,name=status" json:"status,omitempty"`
	RejectionReason string               `protobuf:"bytes,7,opt,name=rejection_reason" json:"rejection_reason,omitempty"`
	CreatedAt     *timestamppb.Timestamp `protobuf:"bytes,8,opt,name=created_at" json:"created_at,omitempty"`
	UpdatedAt     *timestamppb.Timestamp `protobuf:"bytes,9,opt,name=updated_at" json:"updated_at,omitempty"`
}

func (x *GetDocumentResponse) Reset()         {}
func (x *GetDocumentResponse) String() string  { return x.DocumentId }
func (x *GetDocumentResponse) ProtoMessage()  {}

type UpdateDocumentRequest struct {
	state      protoimpl.MessageState
	TenantId   string `protobuf:"bytes,1,opt,name=tenant_id" json:"tenant_id,omitempty"`
	DocumentId string `protobuf:"bytes,2,opt,name=document_id" json:"document_id,omitempty"`
	Action     string `protobuf:"bytes,3,opt,name=action" json:"action,omitempty"`
	Reason     string `protobuf:"bytes,4,opt,name=reason" json:"reason,omitempty"`
}

func (x *UpdateDocumentRequest) Reset()         {}
func (x *UpdateDocumentRequest) String() string  { return x.DocumentId }
func (x *UpdateDocumentRequest) ProtoMessage()  {}

type UpdateDocumentResponse struct {
	state      protoimpl.MessageState
	DocumentId string                 `protobuf:"bytes,1,opt,name=document_id" json:"document_id,omitempty"`
	Status     string                 `protobuf:"bytes,2,opt,name=status" json:"status,omitempty"`
	UpdatedAt  *timestamppb.Timestamp `protobuf:"bytes,3,opt,name=updated_at" json:"updated_at,omitempty"`
}

func (x *UpdateDocumentResponse) Reset()         {}
func (x *UpdateDocumentResponse) String() string  { return x.DocumentId }
func (x *UpdateDocumentResponse) ProtoMessage()  {}

// ── Lifecycle messages ───────────────────────────────────────────────────────

type ListLifecycleEventsRequest struct {
	state      protoimpl.MessageState
	TenantId   string `protobuf:"bytes,1,opt,name=tenant_id" json:"tenant_id,omitempty"`
	CustomerId string `protobuf:"bytes,2,opt,name=customer_id" json:"customer_id,omitempty"`
	Limit      int32  `protobuf:"varint,3,opt,name=limit" json:"limit,omitempty"`
	Offset     int32  `protobuf:"varint,4,opt,name=offset" json:"offset,omitempty"`
}

func (x *ListLifecycleEventsRequest) Reset()         {}
func (x *ListLifecycleEventsRequest) String() string  { return x.CustomerId }
func (x *ListLifecycleEventsRequest) ProtoMessage()  {}

type LifecycleEventProto struct {
	state      protoimpl.MessageState
	EventId    string                 `protobuf:"bytes,1,opt,name=event_id" json:"event_id,omitempty"`
	CustomerId string                 `protobuf:"bytes,2,opt,name=customer_id" json:"customer_id,omitempty"`
	EventType  string                 `protobuf:"bytes,3,opt,name=event_type" json:"event_type,omitempty"`
	FromStatus string                 `protobuf:"bytes,4,opt,name=from_status" json:"from_status,omitempty"`
	ToStatus   string                 `protobuf:"bytes,5,opt,name=to_status" json:"to_status,omitempty"`
	Actor      string                 `protobuf:"bytes,6,opt,name=actor" json:"actor,omitempty"`
	Reason     string                 `protobuf:"bytes,7,opt,name=reason" json:"reason,omitempty"`
	OccurredAt *timestamppb.Timestamp `protobuf:"bytes,8,opt,name=occurred_at" json:"occurred_at,omitempty"`
}

func (x *LifecycleEventProto) Reset()         {}
func (x *LifecycleEventProto) String() string  { return x.EventId }
func (x *LifecycleEventProto) ProtoMessage()  {}

type ListLifecycleEventsResponse struct {
	state  protoimpl.MessageState
	Events []*LifecycleEventProto `protobuf:"bytes,1,rep,name=events" json:"events,omitempty"`
}

func (x *ListLifecycleEventsResponse) Reset()         {}
func (x *ListLifecycleEventsResponse) String() string  { return "" }
func (x *ListLifecycleEventsResponse) ProtoMessage()  {}

// ── KYCCaseService ───────────────────────────────────────────────────────────

type KYCCaseServiceServer interface {
	OpenCase(context.Context, *OpenKYCCaseRequest) (*OpenKYCCaseResponse, error)
	GetCase(context.Context, *GetKYCCaseRequest) (*GetKYCCaseResponse, error)
	UpdateCase(context.Context, *UpdateKYCCaseRequest) (*UpdateKYCCaseResponse, error)
	mustEmbedUnimplementedKYCCaseServiceServer()
}

type UnimplementedKYCCaseServiceServer struct{}

func (UnimplementedKYCCaseServiceServer) OpenCase(context.Context, *OpenKYCCaseRequest) (*OpenKYCCaseResponse, error) {
	return nil, nil
}
func (UnimplementedKYCCaseServiceServer) GetCase(context.Context, *GetKYCCaseRequest) (*GetKYCCaseResponse, error) {
	return nil, nil
}
func (UnimplementedKYCCaseServiceServer) UpdateCase(context.Context, *UpdateKYCCaseRequest) (*UpdateKYCCaseResponse, error) {
	return nil, nil
}
func (UnimplementedKYCCaseServiceServer) mustEmbedUnimplementedKYCCaseServiceServer() {}

func RegisterKYCCaseServiceServer(s *grpc.Server, srv KYCCaseServiceServer) {
	s.RegisterService(&kycCaseServiceDesc, srv)
}

var kycCaseServiceDesc = grpc.ServiceDesc{
	ServiceName: "zoikonex.kyc.v1.KYCCaseService",
	HandlerType: (*KYCCaseServiceServer)(nil),
	Methods: []grpc.MethodDesc{
		{MethodName: "OpenCase", Handler: _KYCCaseService_OpenCase_Handler},
		{MethodName: "GetCase", Handler: _KYCCaseService_GetCase_Handler},
		{MethodName: "UpdateCase", Handler: _KYCCaseService_UpdateCase_Handler},
	},
}

func _KYCCaseService_OpenCase_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(OpenKYCCaseRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(KYCCaseServiceServer).OpenCase(ctx, in)
	}
	info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/zoikonex.kyc.v1.KYCCaseService/OpenCase"}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(KYCCaseServiceServer).OpenCase(ctx, req.(*OpenKYCCaseRequest))
	}
	return interceptor(ctx, in, info, handler)
}

func _KYCCaseService_GetCase_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(GetKYCCaseRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(KYCCaseServiceServer).GetCase(ctx, in)
	}
	info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/zoikonex.kyc.v1.KYCCaseService/GetCase"}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(KYCCaseServiceServer).GetCase(ctx, req.(*GetKYCCaseRequest))
	}
	return interceptor(ctx, in, info, handler)
}

func _KYCCaseService_UpdateCase_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(UpdateKYCCaseRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(KYCCaseServiceServer).UpdateCase(ctx, in)
	}
	info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/zoikonex.kyc.v1.KYCCaseService/UpdateCase"}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(KYCCaseServiceServer).UpdateCase(ctx, req.(*UpdateKYCCaseRequest))
	}
	return interceptor(ctx, in, info, handler)
}

// ── DocumentService ──────────────────────────────────────────────────────────

type DocumentServiceServer interface {
	UploadDocument(context.Context, *UploadDocumentRequest) (*UploadDocumentResponse, error)
	GetDocument(context.Context, *GetDocumentRequest) (*GetDocumentResponse, error)
	UpdateDocument(context.Context, *UpdateDocumentRequest) (*UpdateDocumentResponse, error)
	mustEmbedUnimplementedDocumentServiceServer()
}

type UnimplementedDocumentServiceServer struct{}

func (UnimplementedDocumentServiceServer) UploadDocument(context.Context, *UploadDocumentRequest) (*UploadDocumentResponse, error) {
	return nil, nil
}
func (UnimplementedDocumentServiceServer) GetDocument(context.Context, *GetDocumentRequest) (*GetDocumentResponse, error) {
	return nil, nil
}
func (UnimplementedDocumentServiceServer) UpdateDocument(context.Context, *UpdateDocumentRequest) (*UpdateDocumentResponse, error) {
	return nil, nil
}
func (UnimplementedDocumentServiceServer) mustEmbedUnimplementedDocumentServiceServer() {}

func RegisterDocumentServiceServer(s *grpc.Server, srv DocumentServiceServer) {
	s.RegisterService(&documentServiceDesc, srv)
}

var documentServiceDesc = grpc.ServiceDesc{
	ServiceName: "zoikonex.kyc.v1.DocumentService",
	HandlerType: (*DocumentServiceServer)(nil),
	Methods: []grpc.MethodDesc{
		{MethodName: "UploadDocument", Handler: _DocumentService_UploadDocument_Handler},
		{MethodName: "GetDocument", Handler: _DocumentService_GetDocument_Handler},
		{MethodName: "UpdateDocument", Handler: _DocumentService_UpdateDocument_Handler},
	},
}

func _DocumentService_UploadDocument_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(UploadDocumentRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(DocumentServiceServer).UploadDocument(ctx, in)
	}
	info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/zoikonex.kyc.v1.DocumentService/UploadDocument"}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(DocumentServiceServer).UploadDocument(ctx, req.(*UploadDocumentRequest))
	}
	return interceptor(ctx, in, info, handler)
}

func _DocumentService_GetDocument_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(GetDocumentRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(DocumentServiceServer).GetDocument(ctx, in)
	}
	info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/zoikonex.kyc.v1.DocumentService/GetDocument"}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(DocumentServiceServer).GetDocument(ctx, req.(*GetDocumentRequest))
	}
	return interceptor(ctx, in, info, handler)
}

func _DocumentService_UpdateDocument_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(UpdateDocumentRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(DocumentServiceServer).UpdateDocument(ctx, in)
	}
	info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/zoikonex.kyc.v1.DocumentService/UpdateDocument"}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(DocumentServiceServer).UpdateDocument(ctx, req.(*UpdateDocumentRequest))
	}
	return interceptor(ctx, in, info, handler)
}

// ── LifecycleService ─────────────────────────────────────────────────────────

type LifecycleServiceServer interface {
	ListLifecycleEvents(context.Context, *ListLifecycleEventsRequest) (*ListLifecycleEventsResponse, error)
	mustEmbedUnimplementedLifecycleServiceServer()
}

type UnimplementedLifecycleServiceServer struct{}

func (UnimplementedLifecycleServiceServer) ListLifecycleEvents(context.Context, *ListLifecycleEventsRequest) (*ListLifecycleEventsResponse, error) {
	return nil, nil
}
func (UnimplementedLifecycleServiceServer) mustEmbedUnimplementedLifecycleServiceServer() {}

func RegisterLifecycleServiceServer(s *grpc.Server, srv LifecycleServiceServer) {
	s.RegisterService(&lifecycleServiceDesc, srv)
}

var lifecycleServiceDesc = grpc.ServiceDesc{
	ServiceName: "zoikonex.kyc.v1.LifecycleService",
	HandlerType: (*LifecycleServiceServer)(nil),
	Methods: []grpc.MethodDesc{
		{MethodName: "ListLifecycleEvents", Handler: _LifecycleService_ListLifecycleEvents_Handler},
	},
}

func _LifecycleService_ListLifecycleEvents_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(ListLifecycleEventsRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(LifecycleServiceServer).ListLifecycleEvents(ctx, in)
	}
	info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/zoikonex.kyc.v1.LifecycleService/ListLifecycleEvents"}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(LifecycleServiceServer).ListLifecycleEvents(ctx, req.(*ListLifecycleEventsRequest))
	}
	return interceptor(ctx, in, info, handler)
}
