package grpc

import (
	"context"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"zoikonex/product-catalogue-commercial/internal/delivery/grpc/pb"
	priceRuleUC "zoikonex/product-catalogue-commercial/internal/usecase/pricerule"
)

type priceRuleServer struct {
	usecase priceRuleUC.PriceRuleUsecase
}

func NewPriceRuleServer(usecase priceRuleUC.PriceRuleUsecase) pb.PriceRuleServiceServer {
	return &priceRuleServer{usecase: usecase}
}

func (s *priceRuleServer) CreatePriceRule(ctx context.Context, req *pb.CreatePriceRuleRequest) (*pb.CreatePriceRuleResponse, error) {
	pr, err := s.usecase.CreatePriceRule(ctx,
		"", req.ProductId, req.OfferId, req.TenantId, req.BrandId,
		req.CountryCode, req.JurisdictionCode,
		req.CurrencyCode, req.RoundingPolicyId, req.ChargeStructure, req.BillingPeriod,
		req.CatalogVersionId, "", "", "",
		req.AmountMinorUnits,
		time.Now().UTC(),
		// The gRPC contract has no usage unit yet, so a USAGE_BASED rule
		// created here is refused; create those over HTTP.
		"", 1,
	)
	if err != nil {
		return nil, err
	}
	return &pb.CreatePriceRuleResponse{
		PriceRuleId: pr.PriceRuleID,
		CreatedAt:   timestamppb.New(pr.CreatedAt),
	}, nil
}

func (s *priceRuleServer) GetPriceRule(ctx context.Context, req *pb.GetPriceRuleRequest) (*pb.GetPriceRuleResponse, error) {
	pr, err := s.usecase.GetPriceRule(ctx, req.TenantId, req.PriceRuleId)
	if err != nil {
		return nil, err
	}
	if pr == nil {
		return &pb.GetPriceRuleResponse{}, nil
	}
	return &pb.GetPriceRuleResponse{
		PriceRuleId:      pr.PriceRuleID,
		ProductId:        pr.ProductID,
		TenantId:         pr.TenantID,
		AmountMinorUnits: pr.AmountMinorUnits,
		CurrencyCode:     pr.CurrencyCode,
		ChargeStructure:  pr.ChargeStructure,
		BillingPeriod:    pr.BillingPeriod,
	}, nil
}

func (s *priceRuleServer) UpdatePriceRule(ctx context.Context, req *pb.UpdatePriceRuleRequest) (*pb.UpdatePriceRuleResponse, error) {
	if err := s.usecase.UpdatePriceRule(ctx, req.TenantId, req.PriceRuleId,
		req.AmountMinorUnits, req.CurrencyCode, req.RoundingPolicyId, "", 0, // the gRPC contract carries no unit: keep it
	); err != nil {
		return nil, err
	}
	pr, err := s.usecase.GetPriceRule(ctx, req.TenantId, req.PriceRuleId)
	if err != nil {
		return nil, err
	}
	return &pb.UpdatePriceRuleResponse{
		PriceRuleId: req.PriceRuleId,
		UpdatedAt:   timestamppb.New(pr.UpdatedAt),
	}, nil
}
