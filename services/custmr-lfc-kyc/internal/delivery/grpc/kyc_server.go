package grpc

import (
	"context"
	"errors"
	"log/slog"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	domkyc "zoikonex/custmr-lfc-kyc/internal/domain/kyc"
	"zoikonex/custmr-lfc-kyc/internal/delivery/grpc/pb"
	uckyc "zoikonex/custmr-lfc-kyc/internal/usecase/kyc"
)

type kycCaseGRPCServer struct {
	pb.UnimplementedKYCCaseServiceServer
	uc     uckyc.KYCUsecase
	logger *slog.Logger
}

func NewKYCCaseGRPCServer(uc uckyc.KYCUsecase, logger *slog.Logger) pb.KYCCaseServiceServer {
	return &kycCaseGRPCServer{uc: uc, logger: logger}
}

func (s *kycCaseGRPCServer) OpenCase(ctx context.Context, req *pb.OpenKYCCaseRequest) (*pb.OpenKYCCaseResponse, error) {
	c, err := s.uc.OpenCase(ctx, req.CustomerId, req.TenantId, req.BrandId, req.VerificationLevel, req.CorrelationId, req.TraceId)
	if err != nil {
		return nil, grpcErr(err)
	}
	return &pb.OpenKYCCaseResponse{
		CaseId:    c.CaseID,
		Status:    c.Status,
		CreatedAt: timestamppb.New(c.CreatedAt),
	}, nil
}

func (s *kycCaseGRPCServer) GetCase(ctx context.Context, req *pb.GetKYCCaseRequest) (*pb.GetKYCCaseResponse, error) {
	c, err := s.uc.GetCase(ctx, req.TenantId, req.CaseId)
	if err != nil {
		return nil, grpcErr(err)
	}
	if c == nil {
		return nil, status.Error(codes.NotFound, "KYC case not found")
	}
	return &pb.GetKYCCaseResponse{
		CaseId:            c.CaseID,
		CustomerId:        c.CustomerID,
		TenantId:          c.TenantID,
		Status:            c.Status,
		VerificationLevel: c.VerificationLevel,
		RiskScore:         int32(c.RiskScore),
		RiskLevel:         c.RiskLevel,
		ProviderCaseRef:   c.ProviderCaseRef,
		RejectionReason:   c.RejectionReason,
		CreatedAt:         timestamppb.New(c.CreatedAt),
		UpdatedAt:         timestamppb.New(c.UpdatedAt),
	}, nil
}

func (s *kycCaseGRPCServer) UpdateCase(ctx context.Context, req *pb.UpdateKYCCaseRequest) (*pb.UpdateKYCCaseResponse, error) {
	var err error
	switch req.Action {
	case "SUBMIT":
		_, err = s.uc.SubmitCase(ctx, req.TenantId, req.CaseId, req.ProviderRef, req.ProviderName)
	case "START_REVIEW":
		_, err = s.uc.StartReview(ctx, req.TenantId, req.CaseId)
	case "APPROVE":
		_, err = s.uc.ApproveCase(ctx, req.TenantId, req.CaseId, req.ReviewedBy, int(req.RiskScore), req.RiskLevel, nil)
	case "REJECT":
		_, err = s.uc.RejectCase(ctx, req.TenantId, req.CaseId, req.ReviewedBy, req.Reason)
	case "EXPIRE":
		_, err = s.uc.ExpireCase(ctx, req.TenantId, req.CaseId)
	default:
		return nil, status.Errorf(codes.InvalidArgument, "unknown action: %s", req.Action)
	}
	if err != nil {
		return nil, grpcErr(err)
	}
	c, err := s.uc.GetCase(ctx, req.TenantId, req.CaseId)
	if err != nil {
		return nil, grpcErr(err)
	}
	return &pb.UpdateKYCCaseResponse{
		CaseId:    req.CaseId,
		Status:    c.Status,
		UpdatedAt: timestamppb.New(c.UpdatedAt),
	}, nil
}

func grpcErr(err error) error {
	if errors.Is(err, domkyc.ErrCaseNotFound) {
		return status.Error(codes.NotFound, err.Error())
	}
	if errors.Is(err, domkyc.ErrInvalidTransition) {
		return status.Error(codes.FailedPrecondition, err.Error())
	}
	return status.Error(codes.Internal, err.Error())
}
