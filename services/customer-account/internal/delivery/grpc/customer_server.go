package grpc

import (
	"context"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"
	"zoikonex/customer-account/internal/delivery/grpc/pb"
	customerUC "zoikonex/customer-account/internal/usecase/customer"
)

type customerServer struct {
	usecase customerUC.CustomerUsecase
}

func NewCustomerServer(usecase customerUC.CustomerUsecase) pb.CustomerServiceServer {
	return &customerServer{usecase: usecase}
}

func (s *customerServer) CreateCustomer(ctx context.Context, req *pb.CreateCustomerRequest) (*pb.CreateCustomerResponse, error) {
	customerID := newID()
	c, err := s.usecase.CreateCustomer(ctx,
		customerID, req.PartyId, req.TenantId, req.BrandId,
		req.CustomerType, req.Segment, "", "",
	)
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
	var err error
	switch req.Action {
	case "SUBMIT_KYC":
		err = s.usecase.SubmitForKYC(ctx, req.TenantId, req.CustomerId)
	case "ACTIVATE":
		err = s.usecase.ActivateCustomer(ctx, req.TenantId, req.CustomerId)
	case "SUSPEND":
		err = s.usecase.SuspendCustomer(ctx, req.TenantId, req.CustomerId, req.Reason)
	case "TERMINATE":
		err = s.usecase.TerminateCustomer(ctx, req.TenantId, req.CustomerId, req.Reason)
	default:
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &pb.UpdateCustomerResponse{
		CustomerId: req.CustomerId,
		UpdatedAt:  timestamppb.New(time.Now().UTC()),
	}, nil
}
