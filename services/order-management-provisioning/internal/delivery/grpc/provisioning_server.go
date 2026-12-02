package grpc

import (
	"context"
	"log/slog"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"zoikonex/order-management-provisioning/internal/delivery/grpc/pb"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	ucprov "zoikonex/order-management-provisioning/internal/usecase/provisioning"
)

type provisioningGRPCServer struct {
	pb.UnimplementedProvisioningServiceServer
	uc     ucprov.ProvisioningUsecase
	logger *slog.Logger
}

func NewProvisioningGRPCServer(uc ucprov.ProvisioningUsecase, logger *slog.Logger) pb.ProvisioningServiceServer {
	return &provisioningGRPCServer{uc: uc, logger: logger}
}

func (s *provisioningGRPCServer) CreateProvisioning(ctx context.Context, req *pb.CreateProvisioningRequest) (*pb.CreateProvisioningResponse, error) {
	tenantID, err := authenticatedTenant(ctx, req.TenantId)
	if err != nil {
		return nil, err
	}
	p, err := s.uc.CreateProvisioningRecord(ctx,
		"", req.OrderId, tenantID, pgstore.GetBrandID(ctx), req.CustomerId, req.AccountId, req.SubscriberId,
		req.ProductId, req.NetworkIdentity, req.ServiceType, req.JurisdictionCode,
		req.CorrelationId, req.TraceId,
	)
	if err != nil {
		return nil, grpcErr(err)
	}
	return &pb.CreateProvisioningResponse{
		ProvisioningId: p.ProvisioningID,
		Status:         p.Status,
		CreatedAt:      timestamppb.New(p.CreatedAt),
	}, nil
}

func (s *provisioningGRPCServer) GetProvisioning(ctx context.Context, req *pb.GetProvisioningRequest) (*pb.GetProvisioningResponse, error) {
	tenantID, err := authenticatedTenant(ctx, req.TenantId)
	if err != nil {
		return nil, err
	}
	p, err := s.uc.GetProvisioningRecord(ctx, tenantID, req.ProvisioningId)
	if err != nil {
		return nil, grpcErr(err)
	}
	if p == nil {
		return nil, status.Error(codes.NotFound, "provisioning record not found")
	}
	return &pb.GetProvisioningResponse{
		ProvisioningId:  p.ProvisioningID,
		OrderId:         p.OrderID,
		TenantId:        p.TenantID,
		CustomerId:      p.CustomerID,
		ProductId:       p.ProductID,
		NetworkIdentity: p.NetworkIdentity,
		ServiceType:     p.ServiceType,
		Status:          p.Status,
		FailureReason:   p.FailureReason,
		ProviderRef:     p.ProviderRef,
		CreatedAt:       timestamppb.New(p.CreatedAt),
		UpdatedAt:       timestamppb.New(p.UpdatedAt),
	}, nil
}

func (s *provisioningGRPCServer) UpdateProvisioning(ctx context.Context, req *pb.UpdateProvisioningRequest) (*pb.UpdateProvisioningResponse, error) {
	tenantID, err := authenticatedTenant(ctx, req.TenantId)
	if err != nil {
		return nil, err
	}
	switch req.Action {
	case "START":
		err = s.uc.StartProvisioning(ctx, tenantID, req.ProvisioningId)
	case "ACTIVATE":
		err = s.uc.ActivateProvisioning(ctx, tenantID, req.ProvisioningId, req.ProviderRef, req.NetworkIdentity)
	case "SUSPEND":
		err = s.uc.SuspendProvisioning(ctx, tenantID, req.ProvisioningId, req.Reason)
	case "REACTIVATE":
		err = s.uc.ReactivateProvisioning(ctx, tenantID, req.ProvisioningId)
	case "DEACTIVATE":
		err = s.uc.DeactivateProvisioning(ctx, tenantID, req.ProvisioningId, req.Reason)
	case "FAIL":
		err = s.uc.FailProvisioning(ctx, tenantID, req.ProvisioningId, req.Reason)
	default:
		return nil, status.Errorf(codes.InvalidArgument, "unknown action: %s", req.Action)
	}
	if err != nil {
		return nil, grpcErr(err)
	}
	p, err := s.uc.GetProvisioningRecord(ctx, tenantID, req.ProvisioningId)
	if err != nil {
		return nil, grpcErr(err)
	}
	return &pb.UpdateProvisioningResponse{
		ProvisioningId: req.ProvisioningId,
		Status:         p.Status,
		UpdatedAt:      timestamppb.New(p.UpdatedAt),
	}, nil
}
