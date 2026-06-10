package grpc

import (
	"context"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"zoikonex/product-catalogue-commercial/internal/delivery/grpc/pb"
	offerUC "zoikonex/product-catalogue-commercial/internal/usecase/offer"
)

type offerServer struct {
	usecase offerUC.OfferUsecase
}

func NewOfferServer(usecase offerUC.OfferUsecase) pb.OfferServiceServer {
	return &offerServer{usecase: usecase}
}

func (s *offerServer) CreateOffer(ctx context.Context, req *pb.CreateOfferRequest) (*pb.CreateOfferResponse, error) {
	o, err := s.usecase.CreateOffer(ctx,
		"", req.ProductId, req.TenantId, req.BrandId, req.CountryCode, req.JurisdictionCode,
		req.OfferName, req.Description, "", "", "",
		req.CatalogVersionId, "", "", "",
		int(req.ValidityDays),
		time.Now().UTC(),
	)
	if err != nil {
		return nil, err
	}
	return &pb.CreateOfferResponse{
		OfferId:   o.OfferID,
		Status:    o.Status,
		CreatedAt: timestamppb.New(o.CreatedAt),
	}, nil
}

func (s *offerServer) GetOffer(ctx context.Context, req *pb.GetOfferRequest) (*pb.GetOfferResponse, error) {
	o, err := s.usecase.GetOffer(ctx, req.TenantId, req.OfferId)
	if err != nil {
		return nil, err
	}
	if o == nil {
		return &pb.GetOfferResponse{}, nil
	}
	return &pb.GetOfferResponse{
		OfferId:      o.OfferID,
		ProductId:    o.ProductID,
		TenantId:     o.TenantID,
		OfferName:    o.OfferName,
		Description:  o.Description,
		ValidityDays: int32(o.ValidityDays),
		Status:       o.Status,
	}, nil
}

func (s *offerServer) UpdateOffer(ctx context.Context, req *pb.UpdateOfferRequest) (*pb.UpdateOfferResponse, error) {
	var err error
	switch req.Action {
	case "ACTIVATE":
		err = s.usecase.ActivateOffer(ctx, req.TenantId, req.OfferId)
	case "EXPIRE":
		err = s.usecase.ExpireOffer(ctx, req.TenantId, req.OfferId)
	case "RETIRE":
		err = s.usecase.RetireOffer(ctx, req.TenantId, req.OfferId, req.Reason)
	}
	if err != nil {
		return nil, err
	}
	o, err := s.usecase.GetOffer(ctx, req.TenantId, req.OfferId)
	if err != nil {
		return nil, err
	}
	return &pb.UpdateOfferResponse{
		OfferId:   req.OfferId,
		Status:    o.Status,
		UpdatedAt: timestamppb.New(o.UpdatedAt),
	}, nil
}
