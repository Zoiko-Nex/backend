package grpc

import (
	"context"
	"time"

	"zoikonex/identity-tenancy/internal/delivery/grpc/pb"
	identityUsecase "zoikonex/identity-tenancy/internal/usecase/identity"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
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

	saID := uuid.NewString()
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
	keyID := uuid.NewString()
	plaintext, prefix, hash, err := newAPIKey()
	if err != nil {
		return nil, status.Error(codes.Internal, "could not generate API key")
	}

	var expiry time.Time
	if req.ExpiresAt != nil {
		expiry = req.ExpiresAt.AsTime()
	} else {
		expiry = time.Now().AddDate(1, 0, 0) // default 1 year
	}

	err = s.usecase.IssueAPIKey(ctx, keyID, req.ServiceAccountId, prefix, hash, expiry)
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
	ccID := uuid.NewString()
	clientSuffix, err := randomString(12)
	if err != nil {
		return nil, status.Error(codes.Internal, "could not generate client id")
	}
	clientID := "zkc_" + clientSuffix
	plaintext, secretHash, err := newClientSecret()
	if err != nil {
		return nil, status.Error(codes.Internal, "could not generate client secret")
	}

	err = s.usecase.RegisterClient(ctx, ccID, req.ServiceAccountId, clientID, secretHash, req.RedirectUris, req.AllowedScopes)
	if err != nil {
		return nil, err
	}

	return &pb.RegisterOAuthClientResponse{
		ClientId:              clientID,
		PlaintextClientSecret: plaintext,
	}, nil
}

func (s *machineIdentityServer) RotateOAuthSecret(ctx context.Context, req *pb.RotateOAuthSecretRequest) (*pb.RotateOAuthSecretResponse, error) {
	// The usecase stores what it is given as the secret *hash*; the token
	// endpoint checks it with bcrypt. Passing the plaintext (as before) both
	// stored it in clear and made the rotated client unable to log in.
	plaintext, secretHash, err := newClientSecret()
	if err != nil {
		return nil, status.Error(codes.Internal, "could not generate client secret")
	}
	if err := s.usecase.RotateClientSecret(ctx, req.ClientId, secretHash); err != nil {
		return nil, err
	}

	return &pb.RotateOAuthSecretResponse{
		NewPlaintextClientSecret: plaintext,
	}, nil
}
