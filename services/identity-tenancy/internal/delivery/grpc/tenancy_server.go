package grpc

import (
	"context"
	"time"

	"zoikonex/identity-tenancy/internal/delivery/grpc/pb"
	"zoikonex/identity-tenancy/internal/domain/tenant"
	tenantUsecase "zoikonex/identity-tenancy/internal/usecase/tenant"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type tenancyServer struct {
	usecase tenantUsecase.TenantUsecase
}

func NewTenancyServer(usecase tenantUsecase.TenantUsecase) pb.TenancyServiceServer {
	return &tenancyServer{usecase: usecase}
}

func (s *tenancyServer) ProvisionTenant(ctx context.Context, req *pb.ProvisionTenantRequest) (*pb.ProvisionTenantResponse, error) {
	tenantID := uuid.NewString()
	brandID := uuid.NewString()

	brands := []tenant.Brand{
		{
			ID:       brandID,
			Name:     req.BrandName,
			CodeName: req.BrandCode,
		},
	}

	err := s.usecase.ProvisionTenant(ctx, tenantID, req.Name, req.DomainSuffix, brands)
	if err != nil {
		return nil, err
	}

	return &pb.ProvisionTenantResponse{
		TenantId:  tenantID,
		BrandId:   brandID,
		Status:    "Provisioned",
		CreatedAt: timestamppb.New(time.Now().UTC()),
	}, nil
}

func (s *tenancyServer) SuspendTenant(ctx context.Context, req *pb.SuspendTenantRequest) (*pb.SuspendTenantResponse, error) {
	err := s.usecase.SuspendTenant(ctx, req.TenantId, req.Reason)
	if err != nil {
		return nil, err
	}

	return &pb.SuspendTenantResponse{
		SuspendedAt: timestamppb.New(time.Now().UTC()),
	}, nil
}

func (s *tenancyServer) CreateBrand(ctx context.Context, req *pb.CreateBrandRequest) (*pb.CreateBrandResponse, error) {
	// Not wired to the tenant usecase yet. This used to return an invented
	// brand id without saving anything, so callers believed a brand existed.
	return nil, status.Error(codes.Unimplemented, "CreateBrand is not implemented over gRPC; use the HTTP brands API")
}
