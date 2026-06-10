package grpc

import (
	"context"
	"log/slog"

	"google.golang.org/protobuf/types/known/timestamppb"

	"zoikonex/custmr-lfc-kyc/internal/delivery/grpc/pb"
	uckyc "zoikonex/custmr-lfc-kyc/internal/usecase/kyc"
)

type lifecycleGRPCServer struct {
	pb.UnimplementedLifecycleServiceServer
	uc     uckyc.KYCUsecase
	logger *slog.Logger
}

func NewLifecycleGRPCServer(uc uckyc.KYCUsecase, logger *slog.Logger) pb.LifecycleServiceServer {
	return &lifecycleGRPCServer{uc: uc, logger: logger}
}

func (s *lifecycleGRPCServer) ListLifecycleEvents(ctx context.Context, req *pb.ListLifecycleEventsRequest) (*pb.ListLifecycleEventsResponse, error) {
	limit := int(req.Limit)
	if limit == 0 {
		limit = 20
	}
	events, err := s.uc.ListLifecycleEvents(ctx, req.TenantId, req.CustomerId, limit, int(req.Offset))
	if err != nil {
		return nil, grpcErr(err)
	}
	protos := make([]*pb.LifecycleEventProto, 0, len(events))
	for _, e := range events {
		protos = append(protos, &pb.LifecycleEventProto{
			EventId:    e.EventID,
			CustomerId: e.CustomerID,
			EventType:  e.EventType,
			FromStatus: e.FromStatus,
			ToStatus:   e.ToStatus,
			Actor:      e.Actor,
			Reason:     e.Reason,
			OccurredAt: timestamppb.New(e.OccurredAt),
		})
	}
	return &pb.ListLifecycleEventsResponse{Events: protos}, nil
}
