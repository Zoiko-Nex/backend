package grpc

import (
	"context"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"
	"zoikonex/customer-account/internal/delivery/grpc/pb"
	accountUC "zoikonex/customer-account/internal/usecase/account"
)

type accountServer struct {
	usecase accountUC.AccountUsecase
}

func NewAccountServer(usecase accountUC.AccountUsecase) pb.AccountServiceServer {
	return &accountServer{usecase: usecase}
}

func (s *accountServer) CreateAccount(ctx context.Context, req *pb.CreateAccountRequest) (*pb.CreateAccountResponse, error) {
	accountID := newID()
	var creditLimit *float64
	if req.CreditLimit > 0 {
		creditLimit = &req.CreditLimit
	}

	a, err := s.usecase.CreateAccount(ctx,
		accountID, req.CustomerId, req.TenantId, req.BrandId,
		req.AccountNumber, req.AccountType, req.CurrencyCode,
		req.ParentAccountId, creditLimit, "", "",
	)
	if err != nil {
		return nil, err
	}
	return &pb.CreateAccountResponse{
		AccountId:     a.AccountID,
		AccountNumber: a.AccountNumber,
		AccountStatus: a.AccountStatus,
		CreatedAt:     timestamppb.New(a.CreatedAt),
	}, nil
}

func (s *accountServer) GetAccount(ctx context.Context, req *pb.GetAccountRequest) (*pb.GetAccountResponse, error) {
	a, err := s.usecase.GetAccount(ctx, req.TenantId, req.AccountId)
	if err != nil {
		return nil, err
	}
	return &pb.GetAccountResponse{
		AccountId:       a.AccountID,
		CustomerId:      a.CustomerID,
		AccountNumber:   a.AccountNumber,
		AccountType:     a.AccountType,
		CurrencyCode:    a.CurrencyCode,
		AccountStatus:   a.AccountStatus,
		ParentAccountId: a.ParentAccountID,
	}, nil
}

func (s *accountServer) UpdateAccount(ctx context.Context, req *pb.UpdateAccountRequest) (*pb.UpdateAccountResponse, error) {
	var err error
	switch req.Action {
	case "ACTIVATE":
		err = s.usecase.ActivateAccount(ctx, req.TenantId, req.AccountId)
	case "SUSPEND":
		err = s.usecase.SuspendAccount(ctx, req.TenantId, req.AccountId, req.Reason)
	case "CLOSE":
		err = s.usecase.CloseAccount(ctx, req.TenantId, req.AccountId, req.Reason)
	default:
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &pb.UpdateAccountResponse{
		AccountId: req.AccountId,
		UpdatedAt: timestamppb.New(time.Now().UTC()),
	}, nil
}
