package grpc

import (
	"context"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"
	"zoikonex/identity-tenancy/internal/delivery/grpc/pb"
	identityUsecase "zoikonex/identity-tenancy/internal/usecase/identity"
)

type userServer struct {
	userUsecase  identityUsecase.UserUsecase
	credUsecase  identityUsecase.CredentialUsecase
}

func NewUserServer(userUsecase identityUsecase.UserUsecase, credUsecase identityUsecase.CredentialUsecase) pb.UserServiceServer {
	return &userServer{
		userUsecase: userUsecase,
		credUsecase: credUsecase,
	}
}

type credentialServer struct {
	credUsecase identityUsecase.CredentialUsecase
}

func NewCredentialServer(credUsecase identityUsecase.CredentialUsecase) pb.CredentialServiceServer {
	return &credentialServer{credUsecase: credUsecase}
}

func (s *userServer) RegisterUser(ctx context.Context, req *pb.RegisterUserRequest) (*pb.RegisterUserResponse, error) {
	info, err := ExtractContextInfo(ctx)
	if err != nil {
		return nil, err
	}

	userID := "u-" + time.Now().Format("20060102150405")
	err = s.userUsecase.RegisterUser(ctx, userID, info.TenantID, req.BrandId, req.Email, req.FullName)
	if err != nil {
		return nil, err
	}

	return &pb.RegisterUserResponse{
		UserId:    userID,
		Status:    "Registered",
		CreatedAt: timestamppb.New(time.Now().UTC()),
	}, nil
}

func (s *userServer) ListUsers(ctx context.Context, req *pb.ListUsersRequest) (*pb.ListUsersResponse, error) {
	// Simple mock or query implementation for user listings.
	return &pb.ListUsersResponse{
		Users: []*pb.UserProfile{},
	}, nil
}

func (s *userServer) TerminateUser(ctx context.Context, req *pb.TerminateUserRequest) (*pb.TerminateUserResponse, error) {
	err := s.userUsecase.TerminateUser(ctx, req.UserId)
	if err != nil {
		return nil, err
	}

	return &pb.TerminateUserResponse{
		AnonymizedAt: timestamppb.New(time.Now().UTC()),
	}, nil
}

func (s *credentialServer) SetPassword(ctx context.Context, req *pb.SetPasswordRequest) (*pb.SetPasswordResponse, error) {
	// Simple Argon2id simulation verify/set password.
	verifyFn := func(storedHash, rawPassword string) bool {
		return storedHash == rawPassword // for compilation and simplification
	}

	ok, err := s.credUsecase.VerifyPassword(ctx, req.UserId, req.OldPassword, verifyFn)
	if err != nil {
		return nil, err
	}
	if !ok {
		return &pb.SetPasswordResponse{Success: false}, nil
	}

	err = s.credUsecase.UpdatePassword(ctx, req.UserId, req.NewPassword)
	if err != nil {
		return nil, err
	}

	return &pb.SetPasswordResponse{Success: true}, nil
}

func (s *credentialServer) RegisterWebAuthnKey(ctx context.Context, req *pb.WebAuthnRegisterRequest) (*pb.WebAuthnRegisterResponse, error) {
	id := "w-" + time.Now().Format("20060102150405")
	err := s.credUsecase.AddWebAuthn(ctx, id, req.UserId, req.CredentialId, req.PublicKey)
	if err != nil {
		return nil, err
	}

	return &pb.WebAuthnRegisterResponse{Success: true}, nil
}
