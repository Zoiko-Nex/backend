package grpc

import (
	"context"
	"errors"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	"zoikonex/customer-account/internal/delivery/grpc/pb"
	"zoikonex/customer-account/internal/repository/postgres"
	accountUC "zoikonex/customer-account/internal/usecase/account"
)

type accountServer struct {
	usecase accountUC.AccountUsecase
}

func NewAccountServer(usecase accountUC.AccountUsecase) pb.AccountServiceServer {
	return &accountServer{usecase: usecase}
}

func (s *accountServer) CreateAccount(ctx context.Context, req *pb.CreateAccountRequest) (*pb.CreateAccountResponse, error) {
	// ZN-ADR-011: credit limit arrives as integer minor units + currency, never a float.
	creditCurrency := req.CreditLimitCurrencyCode
	if creditCurrency == "" {
		creditCurrency = req.CurrencyCode
	}
	a, err := s.usecase.CreateAccount(ctx, accountUC.CreateAccountInput{
		ID:                      newID(),
		CustomerID:              req.CustomerId,
		TenantID:                req.TenantId,
		BrandID:                 req.BrandId,
		AccountNumber:           req.AccountNumber,
		AccountType:             req.AccountType,
		CurrencyCode:            req.CurrencyCode,
		ParentAccountID:         req.ParentAccountId,
		CreditLimitMinorUnits:   req.CreditLimitMinorUnits,
		CreditLimitCurrencyCode: creditCurrency,
		DataResidencyRegion:     defaultResidencyRegion,
		CorrelationID:           postgres.GetCorrelationID(ctx),
		SourceSystem:            systemActor,
		CreatedBy:               systemActor,
	})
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
		AccountId:               a.AccountID,
		CustomerId:              a.CustomerID,
		AccountNumber:           a.AccountNumber,
		AccountType:             a.AccountType,
		CurrencyCode:            a.CurrencyCode,
		AccountStatus:           a.AccountStatus,
		ParentAccountId:         a.ParentAccountID,
		CreditLimitMinorUnits:   a.CreditLimitMinorUnits,
		CreditLimitCurrencyCode: a.CreditLimitCurrencyCode,
	}, nil
}

func (s *accountServer) UpdateAccount(ctx context.Context, req *pb.UpdateAccountRequest) (*pb.UpdateAccountResponse, error) {
	causationID := postgres.GetCorrelationID(ctx)
	var err error
	switch req.Action {
	case "ACTIVATE":
		err = s.usecase.ActivateAccount(ctx, req.TenantId, req.AccountId, causationID, systemActor)
	case "SUSPEND":
		err = s.usecase.SuspendAccount(ctx, req.TenantId, req.AccountId, req.Reason, causationID, systemActor)
	case "CLOSE":
		err = s.usecase.CloseAccount(ctx, req.TenantId, req.AccountId, req.Reason, "", causationID, systemActor)
	default:
		return nil, status.Errorf(codes.InvalidArgument, "unknown action %q (valid: ACTIVATE, SUSPEND, CLOSE)", req.Action)
	}
	if errors.Is(err, accountUC.ErrAccountLocked) {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	if err != nil {
		return nil, err
	}
	a, err := s.usecase.GetAccount(ctx, req.TenantId, req.AccountId)
	if err != nil {
		return nil, err
	}
	return &pb.UpdateAccountResponse{
		AccountId:     a.AccountID,
		AccountStatus: a.AccountStatus,
		UpdatedAt:     timestamppb.New(a.UpdatedAt),
	}, nil
}
