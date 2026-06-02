package pb

import (
	"context"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type AuditLogEvent struct {
	Id          string                 `protobuf:"bytes,1,opt,name=id,proto3" json:"id,omitempty"`
	TenantId    string                 `protobuf:"bytes,2,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	EventType   string                 `protobuf:"bytes,3,opt,name=event_type,json=eventType,proto3" json:"event_type,omitempty"`
	ActorId     string                 `protobuf:"bytes,4,opt,name=actor_id,json=actorId,proto3" json:"actor_id,omitempty"`
	ActorType   string                 `protobuf:"bytes,5,opt,name=actor_type,json=actorType,proto3" json:"actor_type,omitempty"`
	ClientIp    string                 `protobuf:"bytes,6,opt,name=client_ip,json=clientIp,proto3" json:"client_ip,omitempty"`
	UserAgent   string                 `protobuf:"bytes,7,opt,name=user_agent,json=userAgent,proto3" json:"user_agent,omitempty"`
	PayloadJson string                 `protobuf:"bytes,8,opt,name=payload_json,json=payloadJson,proto3" json:"payload_json,omitempty"`
	Timestamp   *timestamppb.Timestamp `protobuf:"bytes,9,opt,name=timestamp,proto3" json:"timestamp,omitempty"`
}

type AuditQueryRequest struct {
	ActorId   string                 `protobuf:"bytes,1,opt,name=actor_id,json=actorId,proto3" json:"actor_id,omitempty"`
	EventType string                 `protobuf:"bytes,2,opt,name=event_type,json=eventType,proto3" json:"event_type,omitempty"`
	StartTime *timestamppb.Timestamp `protobuf:"bytes,3,opt,name=start_time,json=startTime,proto3" json:"start_time,omitempty"`
	EndTime   *timestamppb.Timestamp `protobuf:"bytes,4,opt,name=end_time,json=endTime,proto3" json:"end_time,omitempty"`
	Paging    *PaginationRequest     `protobuf:"bytes,5,opt,name=paging,proto3" json:"paging,omitempty"`
}

type AuditQueryResponse struct {
	Events []*AuditLogEvent    `protobuf:"bytes,1,rep,name=events,proto3" json:"events,omitempty"`
	Paging *PaginationResponse `protobuf:"bytes,2,opt,name=paging,proto3" json:"paging,omitempty"`
}

// AuditTrailServiceServer is the server API for AuditTrailService service.
type AuditTrailServiceServer interface {
	ListAuditTrails(context.Context, *AuditQueryRequest) (*AuditQueryResponse, error)
}

func RegisterAuditTrailServiceServer(s *grpc.Server, srv AuditTrailServiceServer) {
	s.RegisterService(&_AuditTrailService_serviceDesc, srv)
}

var _AuditTrailService_serviceDesc = grpc.ServiceDesc{
	ServiceName: "zoikonex.identity.audit.v1.AuditTrailService",
	HandlerType: (*AuditTrailServiceServer)(nil),
	Methods: []grpc.MethodDesc{
		{
			MethodName: "ListAuditTrails",
			Handler:    _AuditTrailService_ListAuditTrails_Handler,
		},
	},
	Streams:  []grpc.StreamDesc{},
	Metadata: "proto/zoikonex/audit.proto",
}

func _AuditTrailService_ListAuditTrails_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(AuditQueryRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(AuditTrailServiceServer).ListAuditTrails(ctx, in)
	}
	info := &grpc.UnaryServerInfo{
		Server:     srv,
		FullMethod: "/zoikonex.identity.audit.v1.AuditTrailService/ListAuditTrails",
	}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(AuditTrailServiceServer).ListAuditTrails(ctx, req.(*AuditQueryRequest))
	}
	return interceptor(ctx, in, info, handler)
}
