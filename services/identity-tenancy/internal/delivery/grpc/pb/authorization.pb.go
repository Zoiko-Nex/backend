package pb

import (
	"context"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type PolicyRule struct {
	Effect          string `protobuf:"bytes,1,opt,name=effect,proto3" json:"effect,omitempty"`
	ActionPattern   string `protobuf:"bytes,2,opt,name=action_pattern,json=actionPattern,proto3" json:"action_pattern,omitempty"`
	ResourcePattern string `protobuf:"bytes,3,opt,name=resource_pattern,json=resourcePattern,proto3" json:"resource_pattern,omitempty"`
	ConditionJson   string `protobuf:"bytes,4,opt,name=condition_json,json=conditionJson,proto3" json:"condition_json,omitempty"`
}

type CreateRoleRequest struct {
	Name        string `protobuf:"bytes,1,opt,name=name,proto3" json:"name,omitempty"`
	Description string `protobuf:"bytes,2,opt,name=description,proto3" json:"description,omitempty"`
}

type CreateRoleResponse struct {
	RoleId    string                 `protobuf:"bytes,1,opt,name=role_id,json=roleId,proto3" json:"role_id,omitempty"`
	Name      string                 `protobuf:"bytes,2,opt,name=name,proto3" json:"name,omitempty"`
	CreatedAt *timestamppb.Timestamp `protobuf:"bytes,3,opt,name=created_at,json=createdAt,proto3" json:"created_at,omitempty"`
}

type MapPolicyRequest struct {
	SubjectId   string        `protobuf:"bytes,1,opt,name=subject_id,json=subjectId,proto3" json:"subject_id,omitempty"`
	SubjectType string        `protobuf:"bytes,2,opt,name=subject_type,json=subjectType,proto3" json:"subject_type,omitempty"`
	Rules       []*PolicyRule `protobuf:"bytes,3,rep,name=rules,proto3" json:"rules,omitempty"`
}

type MapPolicyResponse struct {
	PolicyId  string `protobuf:"bytes,1,opt,name=policy_id,json=policyId,proto3" json:"policy_id,omitempty"`
	SubjectId string `protobuf:"bytes,2,opt,name=subject_id,json=subjectId,proto3" json:"subject_id,omitempty"`
	Status    string `protobuf:"bytes,3,opt,name=status,proto3" json:"status,omitempty"`
	Signature string `protobuf:"bytes,4,opt,name=signature,proto3" json:"signature,omitempty"`
}

type GroupAssignmentRequest struct {
	GroupId string `protobuf:"bytes,1,opt,name=group_id,json=groupId,proto3" json:"group_id,omitempty"`
	UserId  string `protobuf:"bytes,2,opt,name=user_id,json=userId,proto3" json:"user_id,omitempty"`
}

type GroupAssignmentResponse struct {
	Success bool `protobuf:"varint,1,opt,name=success,proto3" json:"success,omitempty"`
}

type CheckAccessRequest struct {
	SubjectId   string            `protobuf:"bytes,1,opt,name=subject_id,json=subjectId,proto3" json:"subject_id,omitempty"`
	SubjectType string            `protobuf:"bytes,2,opt,name=subject_type,json=subjectType,proto3" json:"subject_type,omitempty"`
	Action      string            `protobuf:"bytes,3,opt,name=action,proto3" json:"action,omitempty"`
	ResourceUrn string            `protobuf:"bytes,4,opt,name=resource_urn,json=resourceUrn,proto3" json:"resource_urn,omitempty"`
	Environment map[string]string `protobuf:"bytes,5,rep,name=environment,proto3" json:"environment,omitempty" protobuf_key:"bytes,1,opt,name=key,proto3" protobuf_val:"bytes,2,opt,name=value,proto3"`
}

type CheckAccessResponse struct {
	Allowed      bool   `protobuf:"varint,1,opt,name=allowed,proto3" json:"allowed,omitempty"`
	EvaluationId string `protobuf:"bytes,2,opt,name=evaluation_id,json=evaluationId,proto3" json:"evaluation_id,omitempty"`
}

type SingleAccessCheck struct {
	Action      string            `protobuf:"bytes,1,opt,name=action,proto3" json:"action,omitempty"`
	ResourceUrn string            `protobuf:"bytes,2,opt,name=resource_urn,json=resourceUrn,proto3" json:"resource_urn,omitempty"`
	Environment map[string]string `protobuf:"bytes,3,rep,name=environment,proto3" json:"environment,omitempty" protobuf_key:"bytes,1,opt,name=key,proto3" protobuf_val:"bytes,2,opt,name=value,proto3"`
}

type BatchCheckAccessRequest struct {
	SubjectId   string               `protobuf:"bytes,1,opt,name=subject_id,json=subjectId,proto3" json:"subject_id,omitempty"`
	SubjectType string               `protobuf:"bytes,2,opt,name=subject_type,json=subjectType,proto3" json:"subject_type,omitempty"`
	Checks      []*SingleAccessCheck `protobuf:"bytes,3,rep,name=checks,proto3" json:"checks,omitempty"`
}

type BatchCheckAccessResponse struct {
	Results []*CheckAccessResponse `protobuf:"bytes,1,rep,name=results,proto3" json:"results,omitempty"`
}

// AuthorizationAdminServiceServer is the server API for AuthorizationAdminService service.
type AuthorizationAdminServiceServer interface {
	CreateRole(context.Context, *CreateRoleRequest) (*CreateRoleResponse, error)
	MapAccessPolicy(context.Context, *MapPolicyRequest) (*MapPolicyResponse, error)
	AssignUserToGroup(context.Context, *GroupAssignmentRequest) (*GroupAssignmentResponse, error)
}

func RegisterAuthorizationAdminServiceServer(s *grpc.Server, srv AuthorizationAdminServiceServer) {
	s.RegisterService(&_AuthorizationAdminService_serviceDesc, srv)
}

var _AuthorizationAdminService_serviceDesc = grpc.ServiceDesc{
	ServiceName: "zoikonex.identity.authorization.v1.AuthorizationAdminService",
	HandlerType: (*AuthorizationAdminServiceServer)(nil),
	Methods: []grpc.MethodDesc{
		{
			MethodName: "CreateRole",
			Handler:    _AuthorizationAdminService_CreateRole_Handler,
		},
		{
			MethodName: "MapAccessPolicy",
			Handler:    _AuthorizationAdminService_MapAccessPolicy_Handler,
		},
		{
			MethodName: "AssignUserToGroup",
			Handler:    _AuthorizationAdminService_AssignUserToGroup_Handler,
		},
	},
	Streams:  []grpc.StreamDesc{},
	Metadata: "proto/zoikonex/authorization.proto",
}

func _AuthorizationAdminService_CreateRole_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(CreateRoleRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(AuthorizationAdminServiceServer).CreateRole(ctx, in)
	}
	info := &grpc.UnaryServerInfo{
		Server:     srv,
		FullMethod: "/zoikonex.identity.authorization.v1.AuthorizationAdminService/CreateRole",
	}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(AuthorizationAdminServiceServer).CreateRole(ctx, req.(*CreateRoleRequest))
	}
	return interceptor(ctx, in, info, handler)
}

func _AuthorizationAdminService_MapAccessPolicy_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(MapPolicyRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(AuthorizationAdminServiceServer).MapAccessPolicy(ctx, in)
	}
	info := &grpc.UnaryServerInfo{
		Server:     srv,
		FullMethod: "/zoikonex.identity.authorization.v1.AuthorizationAdminService/MapAccessPolicy",
	}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(AuthorizationAdminServiceServer).MapAccessPolicy(ctx, req.(*MapPolicyRequest))
	}
	return interceptor(ctx, in, info, handler)
}

func _AuthorizationAdminService_AssignUserToGroup_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(GroupAssignmentRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(AuthorizationAdminServiceServer).AssignUserToGroup(ctx, in)
	}
	info := &grpc.UnaryServerInfo{
		Server:     srv,
		FullMethod: "/zoikonex.identity.authorization.v1.AuthorizationAdminService/AssignUserToGroup",
	}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(AuthorizationAdminServiceServer).AssignUserToGroup(ctx, req.(*GroupAssignmentRequest))
	}
	return interceptor(ctx, in, info, handler)
}

// AccessEvaluatorServiceServer is the server API for AccessEvaluatorService service.
type AccessEvaluatorServiceServer interface {
	CheckAccess(context.Context, *CheckAccessRequest) (*CheckAccessResponse, error)
	BatchCheckAccess(context.Context, *BatchCheckAccessRequest) (*BatchCheckAccessResponse, error)
}

func RegisterAccessEvaluatorServiceServer(s *grpc.Server, srv AccessEvaluatorServiceServer) {
	s.RegisterService(&_AccessEvaluatorService_serviceDesc, srv)
}

var _AccessEvaluatorService_serviceDesc = grpc.ServiceDesc{
	ServiceName: "zoikonex.identity.authorization.v1.AccessEvaluatorService",
	HandlerType: (*AccessEvaluatorServiceServer)(nil),
	Methods: []grpc.MethodDesc{
		{
			MethodName: "CheckAccess",
			Handler:    _AccessEvaluatorService_CheckAccess_Handler,
		},
		{
			MethodName: "BatchCheckAccess",
			Handler:    _AccessEvaluatorService_BatchCheckAccess_Handler,
		},
	},
	Streams:  []grpc.StreamDesc{},
	Metadata: "proto/zoikonex/authorization.proto",
}

func _AccessEvaluatorService_CheckAccess_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(CheckAccessRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(AccessEvaluatorServiceServer).CheckAccess(ctx, in)
	}
	info := &grpc.UnaryServerInfo{
		Server:     srv,
		FullMethod: "/zoikonex.identity.authorization.v1.AccessEvaluatorService/CheckAccess",
	}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(AccessEvaluatorServiceServer).CheckAccess(ctx, req.(*CheckAccessRequest))
	}
	return interceptor(ctx, in, info, handler)
}

func _AccessEvaluatorService_BatchCheckAccess_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(BatchCheckAccessRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(AccessEvaluatorServiceServer).BatchCheckAccess(ctx, in)
	}
	info := &grpc.UnaryServerInfo{
		Server:     srv,
		FullMethod: "/zoikonex.identity.authorization.v1.AccessEvaluatorService/BatchCheckAccess",
	}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(AccessEvaluatorServiceServer).BatchCheckAccess(ctx, req.(*BatchCheckAccessRequest))
	}
	return interceptor(ctx, in, info, handler)
}
