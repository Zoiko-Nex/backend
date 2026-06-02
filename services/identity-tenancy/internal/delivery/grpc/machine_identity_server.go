package grpc

import (
	"context"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"
	"zoikonex/identity-tenancy/internal/delivery/grpc/pb"
	identityUsecase "zoikonex/identity-tenancy/internal/usecase/identity"
)

type machineIdentityServer struct {
	usecase identityUsecase.ServiceAccountUsecase
}

func NewMachineIdentityServer(usecase identityUsecase.ServiceAccountUsecase) pb.MachineIdentityServiceServer {
	return &machineIdentityServer{usecase: usecase}
}

func (s *machineIdentityServer) CreateServiceAccount(ctx context.Context, req *pb.CreateServiceAccountRequest) (*pb.CreateServiceAccountResponse, error) {
	info, err := ExtractContextInfo(ctx)
	if err != nil {
		return nil, err
	}

	saID := "sa-" + time.Now().Format("20060102150405")
	err = s.usecase.CreateServiceAccount(ctx, saID, info.TenantID, info.BrandID, req.TechnicalName, req.Description)
	if err != nil {
		return nil, err
	}

	return &pb.CreateServiceAccountResponse{
		ServiceAccountId: saID,
		Status:           "Active",
		CreatedAt:        timestamppb.New(time.Now().UTC()),
	}, nil
}

func (s *machineIdentityServer) SuspendServiceAccount(ctx context.Context, req *pb.SuspendServiceAccountRequest) (*pb.SuspendServiceAccountResponse, error) {
	err := s.usecase.SuspendServiceAccount(ctx, req.ServiceAccountId)
	if err != nil {
		return nil, err
	}

	return &pb.SuspendServiceAccountResponse{
		SuspendedAt: timestamppb.New(time.Now().UTC()),
	}, nil
}

func (s *machineIdentityServer) IssueAPIKey(ctx context.Context, req *pb.IssueAPIKeyRequest) (*pb.IssueAPIKeyResponse, error) {
	keyID := "key-" + time.Now().Format("20060102150405")
	prefix := "zk_" + time.Now().Format("150405")
	hash := "hash-" + time.Now().Format("20060102150405")
	plaintext := "plain-" + time.Now().Format("20060102150405")

	var expiry time.Time
	if req.ExpiresAt != nil {
		expiry = req.ExpiresAt.AsTime()
	} else {
		expiry = time.Now().AddDate(1, 0, 0) // default 1 year
	}

	err := s.usecase.IssueAPIKey(ctx, keyID, req.ServiceAccountId, prefix, hash, expiry)
	if err != nil {
		return nil, err
	}

	return &pb.IssueAPIKeyResponse{
		ApiKeyId:       keyID,
		TokenPrefix:    prefix,
		PlaintextToken: plaintext,
		ExpiresAt:      timestamppb.New(expiry),
	}, nil
}

func (s *machineIdentityServer) RevokeAPIKey(ctx context.Context, req *pb.RevokeAPIKeyRequest) (*pb.RevokeAPIKeyResponse, error) {
	err := s.usecase.RevokeAPIKey(ctx, req.ApiKeyId)
	if err != nil {
		return nil, err
	}

	return &pb.RevokeAPIKeyResponse{
		RevokedAt: timestamppb.New(time.Now().UTC()),
	}, nil
}

func (s *machineIdentityServer) RegisterOAuthClient(ctx context.Context, req *pb.RegisterOAuthClientRequest) (*pb.RegisterOAuthClientResponse, error) {
	ccID := "cc-" + time.Now().Format("20060102150405")
	clientID := "client-" + time.Now().Format("20060102150405")
	secretHash := "secret-hash"
	plaintext := "plaintext-secret"

	err := s.usecase.RegisterClient(ctx, ccID, req.ServiceAccountId, clientID, secretHash, req.RedirectUris, req.AllowedScopes)
	if err != nil {
		return nil, err
	}

	return &pb.RegisterOAuthClientResponse{
		ClientId:              clientID,
		PlaintextClientSecret: plaintext,
	}, nil
}

func (s *machineIdentityServer) RotateOAuthSecret(ctx context.Context, req *pb.RotateOAuthSecretRequest) (*pb.RotateOAuthSecretResponse, error) {
	newSecret := "new-secret"
	err := s.usecase.RotateClientSecret(ctx, req.ClientId, newSecret)
	if err != nil {
		return nil, err
	}

	return &pb.RotateOAuthSecretResponse{
		NewPlaintextClientSecret: newSecret,
	}, nil
}
