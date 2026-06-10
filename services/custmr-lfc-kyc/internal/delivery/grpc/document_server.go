package grpc

import (
	"context"
	"log/slog"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"zoikonex/custmr-lfc-kyc/internal/delivery/grpc/pb"
	uckyc "zoikonex/custmr-lfc-kyc/internal/usecase/kyc"
)

type documentGRPCServer struct {
	pb.UnimplementedDocumentServiceServer
	uc     uckyc.KYCUsecase
	logger *slog.Logger
}

func NewDocumentGRPCServer(uc uckyc.KYCUsecase, logger *slog.Logger) pb.DocumentServiceServer {
	return &documentGRPCServer{uc: uc, logger: logger}
}

func (s *documentGRPCServer) UploadDocument(ctx context.Context, req *pb.UploadDocumentRequest) (*pb.UploadDocumentResponse, error) {
	d, err := s.uc.UploadDocument(ctx,
		req.CaseId, req.CustomerId, req.TenantId,
		req.DocumentType, req.StorageRef, req.MimeType, req.FileSizeBytes,
		req.CorrelationId, req.TraceId,
	)
	if err != nil {
		return nil, grpcErr(err)
	}
	return &pb.UploadDocumentResponse{
		DocumentId: d.DocumentID,
		Status:     d.Status,
		CreatedAt:  timestamppb.New(d.CreatedAt),
	}, nil
}

func (s *documentGRPCServer) GetDocument(ctx context.Context, req *pb.GetDocumentRequest) (*pb.GetDocumentResponse, error) {
	d, err := s.uc.GetDocument(ctx, req.TenantId, req.DocumentId)
	if err != nil {
		return nil, grpcErr(err)
	}
	if d == nil {
		return nil, status.Error(codes.NotFound, "document not found")
	}
	return &pb.GetDocumentResponse{
		DocumentId:      d.DocumentID,
		CaseId:          d.CaseID,
		CustomerId:      d.CustomerID,
		DocumentType:    d.DocumentType,
		StorageRef:      d.StorageRef,
		Status:          d.Status,
		RejectionReason: d.RejectionReason,
		CreatedAt:       timestamppb.New(d.CreatedAt),
		UpdatedAt:       timestamppb.New(d.UpdatedAt),
	}, nil
}

func (s *documentGRPCServer) UpdateDocument(ctx context.Context, req *pb.UpdateDocumentRequest) (*pb.UpdateDocumentResponse, error) {
	var err error
	switch req.Action {
	case "VERIFY":
		_, err = s.uc.VerifyDocument(ctx, req.TenantId, req.DocumentId)
	case "REJECT":
		_, err = s.uc.RejectDocument(ctx, req.TenantId, req.DocumentId, req.Reason)
	default:
		return nil, status.Errorf(codes.InvalidArgument, "unknown action: %s", req.Action)
	}
	if err != nil {
		return nil, grpcErr(err)
	}
	d, err := s.uc.GetDocument(ctx, req.TenantId, req.DocumentId)
	if err != nil {
		return nil, grpcErr(err)
	}
	return &pb.UpdateDocumentResponse{
		DocumentId: req.DocumentId,
		Status:     d.Status,
		UpdatedAt:  timestamppb.New(d.UpdatedAt),
	}, nil
}
