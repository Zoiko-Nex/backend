package grpc

import (
	"context"
	"time"

	"zoikonex/identity-tenancy/internal/delivery/grpc/pb"
	identityUsecase "zoikonex/identity-tenancy/internal/usecase/identity"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type userServer struct {
	userUsecase identityUsecase.UserUsecase
	credUsecase identityUsecase.CredentialUsecase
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

	userID := uuid.NewString()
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
	// Not implemented. This used to answer an empty list, which reads as
	// "this tenant has no users".
	return nil, status.Error(codes.Unimplemented, "ListUsers is not implemented over gRPC; use the HTTP users API")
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
	// Same scheme as the HTTP API and the login path: bcrypt. This used to
	// compare the stored hash to the raw password (so it only accepted a
	// password stored in clear) and stored the new password unhashed.
	if len(req.NewPassword) < minPasswordLength {
		return nil, status.Errorf(codes.InvalidArgument, "new password must be at least %d characters", minPasswordLength)
	}
	verifyFn := func(storedHash, rawPassword string) bool {
		return bcrypt.CompareHashAndPassword([]byte(storedHash), []byte(rawPassword)) == nil
	}

	ok, err := s.credUsecase.VerifyPassword(ctx, req.UserId, req.OldPassword, verifyFn)
	if err != nil {
		return nil, err
	}
	if !ok {
		return &pb.SetPasswordResponse{Success: false}, nil
	}

	newHash, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), bcrypt.DefaultCost)
	if err != nil {
		return nil, status.Error(codes.Internal, "could not hash password")
	}
	err = s.credUsecase.UpdatePassword(ctx, req.UserId, string(newHash))
	if err != nil {
		return nil, err
	}

	return &pb.SetPasswordResponse{Success: true}, nil
}

func (s *credentialServer) RegisterWebAuthnKey(ctx context.Context, req *pb.WebAuthnRegisterRequest) (*pb.WebAuthnRegisterResponse, error) {
	id := uuid.NewString()
	err := s.credUsecase.AddWebAuthn(ctx, id, req.UserId, req.CredentialId, req.PublicKey)
	if err != nil {
		return nil, err
	}

	return &pb.WebAuthnRegisterResponse{Success: true}, nil
}
