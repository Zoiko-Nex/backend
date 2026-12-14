package grpc

import (
	"context"
	"errors"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	"zoikonex/customer-account/internal/delivery/grpc/pb"
	"zoikonex/customer-account/internal/repository/postgres"
	customerUC "zoikonex/customer-account/internal/usecase/customer"
)

type customerServer struct {
	usecase customerUC.CustomerUsecase
}

func NewCustomerServer(usecase customerUC.CustomerUsecase) pb.CustomerServiceServer {
	return &customerServer{usecase: usecase}
}

func (s *customerServer) CreateCustomer(ctx context.Context, req *pb.CreateCustomerRequest) (*pb.CreateCustomerResponse, error) {
	c, err := s.usecase.CreateCustomer(ctx, customerUC.CreateCustomerInput{
		ID:                  newID(),
		PartyID:             req.PartyId,
		TenantID:            req.TenantId,
		BrandID:             req.BrandId,
		CustomerType:        req.CustomerType,
		Segment:             req.Segment,
		DataResidencyRegion: defaultResidencyRegion,
		CorrelationID:       postgres.GetCorrelationID(ctx),
		SourceSystem:        systemActor,
		CreatedBy:           systemActor,
	})
	if err != nil {
		return nil, err
	}
	return &pb.CreateCustomerResponse{
		CustomerId:      c.CustomerID,
		LifecycleStatus: c.LifecycleStatus,
		CreatedAt:       timestamppb.New(c.CreatedAt),
	}, nil
}

func (s *customerServer) GetCustomer(ctx context.Context, req *pb.GetCustomerRequest) (*pb.GetCustomerResponse, error) {
	c, err := s.usecase.GetCustomer(ctx, req.TenantId, req.CustomerId)
	if err != nil {
		return nil, err
	}
	return &pb.GetCustomerResponse{
		CustomerId:      c.CustomerID,
		PartyId:         c.PartyID,
		TenantId:        c.TenantID,
		CustomerType:    c.CustomerType,
		LifecycleStatus: c.LifecycleStatus,
		KycStatus:       c.KYCStatus,
	}, nil
}

func (s *customerServer) UpdateCustomer(ctx context.Context, req *pb.UpdateCustomerRequest) (*pb.UpdateCustomerResponse, error) {
	causationID := postgres.GetCorrelationID(ctx)
	var err error
	switch req.Action {
	case "SUBMIT_KYC":
		err = s.usecase.SubmitForKYC(ctx, req.TenantId, req.CustomerId, causationID, systemActor)
	case "ACTIVATE":
		err = s.usecase.ActivateCustomer(ctx, req.TenantId, req.CustomerId, "", causationID, systemActor)
	case "SUSPEND":
		err = s.usecase.SuspendCustomer(ctx, req.TenantId, req.CustomerId, req.Reason, causationID, systemActor)
	case "TERMINATE":
		err = s.usecase.TerminateCustomer(ctx, req.TenantId, req.CustomerId, req.Reason, "", causationID, systemActor)
	default:
		return nil, status.Errorf(codes.InvalidArgument, "unknown action %q (valid: SUBMIT_KYC, ACTIVATE, SUSPEND, TERMINATE)", req.Action)
	}
	// Activation needs a KYC check made with the caller's token, which a gRPC
	// call does not carry, so it is refused here rather than assumed approved.
	if errors.Is(err, customerUC.ErrKYCNotApproved) {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	if errors.Is(err, customerUC.ErrKYCCheckUnavailable) {
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	if err != nil {
		return nil, err
	}
	c, err := s.usecase.GetCustomer(ctx, req.TenantId, req.CustomerId)
	if err != nil {
		return nil, err
	}
	return &pb.UpdateCustomerResponse{
		CustomerId:      c.CustomerID,
		LifecycleStatus: c.LifecycleStatus,
		UpdatedAt:       timestamppb.New(c.UpdatedAt),
	}, nil
}
