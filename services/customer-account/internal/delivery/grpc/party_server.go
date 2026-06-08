package grpc

import (
	"context"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"
	"zoikonex/customer-account/internal/delivery/grpc/pb"
	partyUC "zoikonex/customer-account/internal/usecase/party"
)

type partyServer struct {
	usecase partyUC.PartyUsecase
}

func NewPartyServer(usecase partyUC.PartyUsecase) pb.PartyServiceServer {
	return &partyServer{usecase: usecase}
}

func (s *partyServer) CreateParty(ctx context.Context, req *pb.CreatePartyRequest) (*pb.CreatePartyResponse, error) {
	partyID := newID()
	p, err := s.usecase.CreateParty(ctx,
		partyID, req.TenantId, req.BrandId, req.PartyType,
		req.FirstName, req.MiddleName, req.LastName, req.LegalName,
		nil, "", "",
	)
	if err != nil {
		return nil, err
	}
	return &pb.CreatePartyResponse{
		PartyId:   p.PartyID,
		Status:    p.Status,
		CreatedAt: timestamppb.New(p.CreatedAt),
	}, nil
}

func (s *partyServer) GetParty(ctx context.Context, req *pb.GetPartyRequest) (*pb.GetPartyResponse, error) {
	p, err := s.usecase.GetParty(ctx, req.TenantId, req.PartyId)
	if err != nil {
		return nil, err
	}
	return &pb.GetPartyResponse{
		PartyId:   p.PartyID,
		TenantId:  p.TenantID,
		BrandId:   p.BrandID,
		PartyType: p.PartyType,
		FirstName: p.FirstName,
		LastName:  p.LastName,
		LegalName: p.LegalName,
		Status:    p.Status,
	}, nil
}

func (s *partyServer) UpdateParty(ctx context.Context, req *pb.UpdatePartyRequest) (*pb.UpdatePartyResponse, error) {
	p, err := s.usecase.UpdateParty(ctx, req.TenantId, req.PartyId, req.FirstName, req.MiddleName, req.LastName, req.LegalName)
	if err != nil {
		return nil, err
	}
	return &pb.UpdatePartyResponse{
		PartyId:   p.PartyID,
		UpdatedAt: timestamppb.New(p.UpdatedAt),
	}, nil
}

func newID() string {
	return "id_" + time.Now().Format("20060102150405999")
}
