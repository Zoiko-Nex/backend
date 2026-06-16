package grpc

import (
	"context"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"
	"zoikonex/customer-account/internal/delivery/grpc/pb"
	"zoikonex/customer-account/internal/repository/postgres"
	partyUC "zoikonex/customer-account/internal/usecase/party"
)

// defaultResidencyRegion is used when a request does not carry a residency hint.
// ZN-ADR-007: in production this MUST be resolved from the tenant's residency
// configuration, not defaulted. It is wired to the migration default for now.
const defaultResidencyRegion = "us-east-1"

// systemActor identifies the service when no end-user subject is plumbed through
// (no auth subject is currently propagated into these servers).
const systemActor = "customer-account-grpc"

type partyServer struct {
	usecase partyUC.PartyUsecase
}

func NewPartyServer(usecase partyUC.PartyUsecase) pb.PartyServiceServer {
	return &partyServer{usecase: usecase}
}

func (s *partyServer) CreateParty(ctx context.Context, req *pb.CreatePartyRequest) (*pb.CreatePartyResponse, error) {
	p, err := s.usecase.CreateParty(ctx, partyUC.CreatePartyInput{
		ID:                  newID(),
		TenantID:            req.TenantId,
		BrandID:             req.BrandId,
		PartyType:           req.PartyType,
		PIIToken:            req.PiiToken,
		DataResidencyRegion: residencyOrDefault(req.DataResidencyRegion),
		JurisdictionCode:    req.JurisdictionCode,
		CorrelationID:       postgres.GetCorrelationID(ctx),
		SourceSystem:        systemActor,
		CreatedBy:           systemActor,
	})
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
		PiiToken:  p.PIIToken,
		Status:    p.Status,
	}, nil
}

// UpdateParty rotates the PII vault token. Raw PII never crosses this boundary.
func (s *partyServer) UpdateParty(ctx context.Context, req *pb.UpdatePartyRequest) (*pb.UpdatePartyResponse, error) {
	p, err := s.usecase.UpdatePIIToken(ctx, req.TenantId, req.PartyId, req.PiiToken,
		postgres.GetCorrelationID(ctx), systemActor)
	if err != nil {
		return nil, err
	}
	return &pb.UpdatePartyResponse{
		PartyId:   p.PartyID,
		UpdatedAt: timestamppb.New(p.UpdatedAt),
	}, nil
}

func residencyOrDefault(region string) string {
	if region == "" {
		return defaultResidencyRegion
	}
	return region
}

func newID() string {
	return "id_" + time.Now().Format("20060102150405999")
}
