package grpc

import (
	"context"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"
	"zoikonex/identity-tenancy/internal/delivery/grpc/pb"
	"zoikonex/identity-tenancy/internal/domain/tenant"
	tenantUsecase "zoikonex/identity-tenancy/internal/usecase/tenant"
)

type tenancyServer struct {
	usecase tenantUsecase.TenantUsecase
}

func NewTenancyServer(usecase tenantUsecase.TenantUsecase) pb.TenancyServiceServer {
	return &tenancyServer{usecase: usecase}
}

func (s *tenancyServer) ProvisionTenant(ctx context.Context, req *pb.ProvisionTenantRequest) (*pb.ProvisionTenantResponse, error) {
	tenantID := "t-" + time.Now().Format("20060102150405")
	brandID := "b-" + time.Now().Format("20060102150405")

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
	// Not fully orchestrated in TenantUsecase, but we can write a placeholder brand creation.
	brandID := "b-" + time.Now().Format("20060102150405")
	return &pb.CreateBrandResponse{
		BrandId: brandID,
	}, nil
}
