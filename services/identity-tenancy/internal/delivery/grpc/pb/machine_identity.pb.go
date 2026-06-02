package pb

import (
	"context"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type ServiceAccountProfile struct {
	Id            string `protobuf:"bytes,1,opt,name=id,proto3" json:"id,omitempty"`
	TechnicalName string `protobuf:"bytes,2,opt,name=technical_name,json=technicalName,proto3" json:"technical_name,omitempty"`
	Description   string `protobuf:"bytes,3,opt,name=description,proto3" json:"description,omitempty"`
	Status        string `protobuf:"bytes,4,opt,name=status,proto3" json:"status,omitempty"`
}

type CreateServiceAccountRequest struct {
	TechnicalName string `protobuf:"bytes,1,opt,name=technical_name,json=technicalName,proto3" json:"technical_name,omitempty"`
	Description   string `protobuf:"bytes,2,opt,name=description,proto3" json:"description,omitempty"`
}

type CreateServiceAccountResponse struct {
	ServiceAccountId string                 `protobuf:"bytes,1,opt,name=service_account_id,json=serviceAccountId,proto3" json:"service_account_id,omitempty"`
	Status           string                 `protobuf:"bytes,2,opt,name=status,proto3" json:"status,omitempty"`
	CreatedAt        *timestamppb.Timestamp `protobuf:"bytes,3,opt,name=created_at,json=createdAt,proto3" json:"created_at,omitempty"`
}

type SuspendServiceAccountRequest struct {
	ServiceAccountId string `protobuf:"bytes,1,opt,name=service_account_id,json=serviceAccountId,proto3" json:"service_account_id,omitempty"`
	Reason           string `protobuf:"bytes,2,opt,name=reason,proto3" json:"reason,omitempty"`
}

type SuspendServiceAccountResponse struct {
	SuspendedAt *timestamppb.Timestamp `protobuf:"bytes,1,opt,name=suspended_at,json=suspendedAt,proto3" json:"suspended_at,omitempty"`
}

type IssueAPIKeyRequest struct {
	ServiceAccountId string                 `protobuf:"bytes,1,opt,name=service_account_id,json=serviceAccountId,proto3" json:"service_account_id,omitempty"`
	ExpiresAt        *timestamppb.Timestamp `protobuf:"bytes,2,opt,name=expires_at,json=expiresAt,proto3" json:"expires_at,omitempty"`
}

type IssueAPIKeyResponse struct {
	ApiKeyId       string                 `protobuf:"bytes,1,opt,name=api_key_id,json=apiKeyId,proto3" json:"api_key_id,omitempty"`
	TokenPrefix    string                 `protobuf:"bytes,2,opt,name=token_prefix,json=tokenPrefix,proto3" json:"token_prefix,omitempty"`
	PlaintextToken string                 `protobuf:"bytes,3,opt,name=plaintext_token,json=plaintextToken,proto3" json:"plaintext_token,omitempty"`
	ExpiresAt      *timestamppb.Timestamp `protobuf:"bytes,4,opt,name=expires_at,json=expiresAt,proto3" json:"expires_at,omitempty"`
}

type RevokeAPIKeyRequest struct {
	ApiKeyId string `protobuf:"bytes,1,opt,name=api_key_id,json=apiKeyId,proto3" json:"api_key_id,omitempty"`
}

type RevokeAPIKeyResponse struct {
	RevokedAt *timestamppb.Timestamp `protobuf:"bytes,1,opt,name=revoked_at,json=revokedAt,proto3" json:"revoked_at,omitempty"`
}

type RegisterOAuthClientRequest struct {
	ServiceAccountId string   `protobuf:"bytes,1,opt,name=service_account_id,json=serviceAccountId,proto3" json:"service_account_id,omitempty"`
	RedirectUris     []string `protobuf:"bytes,2,rep,name=redirect_uris,json=redirectUris,proto3" json:"redirect_uris,omitempty"`
	AllowedScopes    []string `protobuf:"bytes,3,rep,name=allowed_scopes,json=allowedScopes,proto3" json:"allowed_scopes,omitempty"`
}

type RegisterOAuthClientResponse struct {
	ClientId              string `protobuf:"bytes,1,opt,name=client_id,json=clientId,proto3" json:"client_id,omitempty"`
	PlaintextClientSecret string `protobuf:"bytes,2,opt,name=plaintext_client_secret,json=plaintextClientSecret,proto3" json:"plaintext_client_secret,omitempty"`
}

type RotateOAuthSecretRequest struct {
	ClientId string `protobuf:"bytes,1,opt,name=client_id,json=clientId,proto3" json:"client_id,omitempty"`
}

type RotateOAuthSecretResponse struct {
	NewPlaintextClientSecret string `protobuf:"bytes,1,opt,name=new_plaintext_client_secret,json=newPlaintextClientSecret,proto3" json:"new_plaintext_client_secret,omitempty"`
}

// MachineIdentityServiceServer is the server API for MachineIdentityService service.
type MachineIdentityServiceServer interface {
	CreateServiceAccount(context.Context, *CreateServiceAccountRequest) (*CreateServiceAccountResponse, error)
	SuspendServiceAccount(context.Context, *SuspendServiceAccountRequest) (*SuspendServiceAccountResponse, error)
	IssueAPIKey(context.Context, *IssueAPIKeyRequest) (*IssueAPIKeyResponse, error)
	RevokeAPIKey(context.Context, *RevokeAPIKeyRequest) (*RevokeAPIKeyResponse, error)
	RegisterOAuthClient(context.Context, *RegisterOAuthClientRequest) (*RegisterOAuthClientResponse, error)
	RotateOAuthSecret(context.Context, *RotateOAuthSecretRequest) (*RotateOAuthSecretResponse, error)
}

func RegisterMachineIdentityServiceServer(s *grpc.Server, srv MachineIdentityServiceServer) {
	s.RegisterService(&_MachineIdentityService_serviceDesc, srv)
}

var _MachineIdentityService_serviceDesc = grpc.ServiceDesc{
	ServiceName: "zoikonex.identity.machine.v1.MachineIdentityService",
	HandlerType: (*MachineIdentityServiceServer)(nil),
	Methods: []grpc.MethodDesc{
		{
			MethodName: "CreateServiceAccount",
			Handler:    _MachineIdentityService_CreateServiceAccount_Handler,
		},
		{
			MethodName: "SuspendServiceAccount",
			Handler:    _MachineIdentityService_SuspendServiceAccount_Handler,
		},
		{
			MethodName: "IssueAPIKey",
			Handler:    _MachineIdentityService_IssueAPIKey_Handler,
		},
		{
			MethodName: "RevokeAPIKey",
			Handler:    _MachineIdentityService_RevokeAPIKey_Handler,
		},
		{
			MethodName: "RegisterOAuthClient",
			Handler:    _MachineIdentityService_RegisterOAuthClient_Handler,
		},
		{
			MethodName: "RotateOAuthSecret",
			Handler:    _MachineIdentityService_RotateOAuthSecret_Handler,
		},
	},
	Streams:  []grpc.StreamDesc{},
	Metadata: "proto/zoikonex/machine_identity.proto",
}

func _MachineIdentityService_CreateServiceAccount_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(CreateServiceAccountRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(MachineIdentityServiceServer).CreateServiceAccount(ctx, in)
	}
	info := &grpc.UnaryServerInfo{
		Server:     srv,
		FullMethod: "/zoikonex.identity.machine.v1.MachineIdentityService/CreateServiceAccount",
	}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(MachineIdentityServiceServer).CreateServiceAccount(ctx, req.(*CreateServiceAccountRequest))
	}
	return interceptor(ctx, in, info, handler)
}

func _MachineIdentityService_SuspendServiceAccount_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(SuspendServiceAccountRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(MachineIdentityServiceServer).SuspendServiceAccount(ctx, in)
	}
	info := &grpc.UnaryServerInfo{
		Server:     srv,
		FullMethod: "/zoikonex.identity.machine.v1.MachineIdentityService/SuspendServiceAccount",
	}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(MachineIdentityServiceServer).SuspendServiceAccount(ctx, req.(*SuspendServiceAccountRequest))
	}
	return interceptor(ctx, in, info, handler)
}

func _MachineIdentityService_IssueAPIKey_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(IssueAPIKeyRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(MachineIdentityServiceServer).IssueAPIKey(ctx, in)
	}
	info := &grpc.UnaryServerInfo{
		Server:     srv,
		FullMethod: "/zoikonex.identity.machine.v1.MachineIdentityService/IssueAPIKey",
	}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(MachineIdentityServiceServer).IssueAPIKey(ctx, req.(*IssueAPIKeyRequest))
	}
	return interceptor(ctx, in, info, handler)
}

func _MachineIdentityService_RevokeAPIKey_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(RevokeAPIKeyRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(MachineIdentityServiceServer).RevokeAPIKey(ctx, in)
	}
	info := &grpc.UnaryServerInfo{
		Server:     srv,
		FullMethod: "/zoikonex.identity.machine.v1.MachineIdentityService/RevokeAPIKey",
	}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(MachineIdentityServiceServer).RevokeAPIKey(ctx, req.(*RevokeAPIKeyRequest))
	}
	return interceptor(ctx, in, info, handler)
}

func _MachineIdentityService_RegisterOAuthClient_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(RegisterOAuthClientRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(MachineIdentityServiceServer).RegisterOAuthClient(ctx, in)
	}
	info := &grpc.UnaryServerInfo{
		Server:     srv,
		FullMethod: "/zoikonex.identity.machine.v1.MachineIdentityService/RegisterOAuthClient",
	}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(MachineIdentityServiceServer).RegisterOAuthClient(ctx, req.(*RegisterOAuthClientRequest))
	}
	return interceptor(ctx, in, info, handler)
}

func _MachineIdentityService_RotateOAuthSecret_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(RotateOAuthSecretRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(MachineIdentityServiceServer).RotateOAuthSecret(ctx, in)
	}
	info := &grpc.UnaryServerInfo{
		Server:     srv,
		FullMethod: "/zoikonex.identity.machine.v1.MachineIdentityService/RotateOAuthSecret",
	}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(MachineIdentityServiceServer).RotateOAuthSecret(ctx, req.(*RotateOAuthSecretRequest))
	}
	return interceptor(ctx, in, info, handler)
}
