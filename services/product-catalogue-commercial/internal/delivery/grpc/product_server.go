package grpc

import (
	"context"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"zoikonex/product-catalogue-commercial/internal/delivery/grpc/pb"
	productUC "zoikonex/product-catalogue-commercial/internal/usecase/product"
)

type productServer struct {
	usecase productUC.ProductUsecase
}

func NewProductServer(usecase productUC.ProductUsecase) pb.ProductServiceServer {
	return &productServer{usecase: usecase}
}

func (s *productServer) CreateProduct(ctx context.Context, req *pb.CreateProductRequest) (*pb.CreateProductResponse, error) {
	p, err := s.usecase.CreateProduct(ctx,
		"", req.TenantId, req.BrandId, req.CountryCode, req.JurisdictionCode,
		req.ProductName, req.ProductType, req.ChargingModel, req.ChargeStructure,
		req.CurrencyCode, req.TaxCategory, req.CatalogVersionId, req.PolicyVersionId,
		"", "",
		time.Now().UTC(),
	)
	if err != nil {
		return nil, err
	}
	return &pb.CreateProductResponse{
		ProductId: p.ProductID,
		Status:    p.Status,
		CreatedAt: timestamppb.New(p.CreatedAt),
	}, nil
}

func (s *productServer) GetProduct(ctx context.Context, req *pb.GetProductRequest) (*pb.GetProductResponse, error) {
	p, err := s.usecase.GetProduct(ctx, req.TenantId, req.ProductId)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return &pb.GetProductResponse{}, nil
	}
	return &pb.GetProductResponse{
		ProductId:        p.ProductID,
		TenantId:         p.TenantID,
		BrandId:          p.BrandID,
		ProductName:      p.ProductName,
		ProductType:      p.ProductType,
		ChargingModel:    p.ChargingModel,
		ChargeStructure:  p.ChargeStructure,
		CurrencyCode:     p.CurrencyCode,
		TaxCategory:      p.TaxCategory,
		Status:           p.Status,
		CatalogVersionId: p.CatalogVersionID,
	}, nil
}

func (s *productServer) UpdateProduct(ctx context.Context, req *pb.UpdateProductRequest) (*pb.UpdateProductResponse, error) {
	var err error
	switch req.Action {
	case "SUBMIT_FOR_REVIEW":
		err = s.usecase.SubmitForReview(ctx, req.TenantId, req.ProductId)
	case "ACTIVATE":
		err = s.usecase.ActivateProduct(ctx, req.TenantId, req.ProductId)
	case "SUSPEND":
		err = s.usecase.SuspendProduct(ctx, req.TenantId, req.ProductId, req.Reason)
	case "RETIRE":
		err = s.usecase.RetireProduct(ctx, req.TenantId, req.ProductId, req.Reason)
	}
	if err != nil {
		return nil, err
	}
	p, err := s.usecase.GetProduct(ctx, req.TenantId, req.ProductId)
	if err != nil {
		return nil, err
	}
	return &pb.UpdateProductResponse{
		ProductId: req.ProductId,
		Status:    p.Status,
		UpdatedAt: timestamppb.New(p.UpdatedAt),
	}, nil
}
