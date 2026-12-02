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

type simGRPCServer struct {
	pb.UnimplementedSIMServiceServer
	uc     ucprov.ProvisioningUsecase
	logger *slog.Logger
}

func NewSIMGRPCServer(uc ucprov.ProvisioningUsecase, logger *slog.Logger) pb.SIMServiceServer {
	return &simGRPCServer{uc: uc, logger: logger}
}

func (s *simGRPCServer) AddSIM(ctx context.Context, req *pb.AddSIMRequest) (*pb.AddSIMResponse, error) {
	tenantID, err := authenticatedTenant(ctx, req.TenantId)
	if err != nil {
		return nil, err
	}
	sim, err := s.uc.AddSIMToInventory(ctx,
		"", tenantID, pgstore.GetBrandID(ctx), req.Iccid, req.Eid, req.Imsi, req.Msisdn, req.SimType,
		req.JurisdictionCode, req.CorrelationId, req.TraceId,
	)
	if err != nil {
		return nil, grpcErr(err)
	}
	return &pb.AddSIMResponse{
		SimId:     sim.SIMID,
		Status:    sim.Status,
		CreatedAt: timestamppb.New(sim.CreatedAt),
	}, nil
}

func (s *simGRPCServer) GetSIM(ctx context.Context, req *pb.GetSIMRequest) (*pb.GetSIMResponse, error) {
	tenantID, err := authenticatedTenant(ctx, req.TenantId)
	if err != nil {
		return nil, err
	}
	sim, err := s.uc.GetSIM(ctx, tenantID, req.SimId)
	if err != nil {
		return nil, grpcErr(err)
	}
	if sim == nil {
		return nil, status.Error(codes.NotFound, "sim not found")
	}
	return &pb.GetSIMResponse{
		SimId:              sim.SIMID,
		TenantId:           sim.TenantID,
		Iccid:              sim.ICCID,
		Eid:                sim.EID,
		Imsi:               sim.IMSI,
		Msisdn:             sim.MSISDN,
		SimType:            sim.SIMType,
		Status:             sim.Status,
		AssignedCustomerId: sim.AssignedCustomerID,
		AssignedAccountId:  sim.AssignedAccountID,
		ProvisioningId:     sim.ProvisioningID,
		CreatedAt:          timestamppb.New(sim.CreatedAt),
		UpdatedAt:          timestamppb.New(sim.UpdatedAt),
	}, nil
}

func (s *simGRPCServer) UpdateSIM(ctx context.Context, req *pb.UpdateSIMRequest) (*pb.UpdateSIMResponse, error) {
	tenantID, err := authenticatedTenant(ctx, req.TenantId)
	if err != nil {
		return nil, err
	}
	switch req.Action {
	case "ASSIGN":
		err = s.uc.AssignSIM(ctx, tenantID, req.SimId, req.CustomerId, req.AccountId, req.SubscriberId, req.OrderId)
	case "ACTIVATE":
		err = s.uc.ActivateSIM(ctx, tenantID, req.SimId, req.Msisdn)
	case "SUSPEND":
		err = s.uc.SuspendSIM(ctx, tenantID, req.SimId, req.Reason)
	case "REACTIVATE":
		err = s.uc.ReactivateSIM(ctx, tenantID, req.SimId)
	case "TERMINATE":
		err = s.uc.TerminateSIM(ctx, tenantID, req.SimId, req.Reason)
	case "REPLACE":
		err = s.uc.ReplaceSIM(ctx, tenantID, req.SimId, req.Reason)
	default:
		return nil, status.Errorf(codes.InvalidArgument, "unknown action: %s", req.Action)
	}
	if err != nil {
		return nil, grpcErr(err)
	}
	sim, err := s.uc.GetSIM(ctx, tenantID, req.SimId)
	if err != nil {
		return nil, grpcErr(err)
	}
	return &pb.UpdateSIMResponse{
		SimId:     req.SimId,
		Status:    sim.Status,
		UpdatedAt: timestamppb.New(sim.UpdatedAt),
	}, nil
}
