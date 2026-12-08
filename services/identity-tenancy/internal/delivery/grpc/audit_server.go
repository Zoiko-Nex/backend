package grpc

import (
	"context"
	"time"

	"zoikonex/identity-tenancy/internal/delivery/grpc/pb"
	auditUsecase "zoikonex/identity-tenancy/internal/usecase/audit"

	"google.golang.org/protobuf/types/known/timestamppb"
)

type auditServer struct {
	usecase auditUsecase.AuditUsecase
}

func NewAuditServer(usecase auditUsecase.AuditUsecase) pb.AuditTrailServiceServer {
	return &auditServer{usecase: usecase}
}

func (s *auditServer) ListAuditTrails(ctx context.Context, req *pb.AuditQueryRequest) (*pb.AuditQueryResponse, error) {
	info, err := ExtractContextInfo(ctx)
	if err != nil {
		return nil, err
	}

	var startTime, endTime time.Time
	if req.StartTime != nil {
		startTime = req.StartTime.AsTime()
	}
	if req.EndTime != nil {
		endTime = req.EndTime.AsTime()
	}

	limit := 20
	cursor := ""
	if req.Paging != nil {
		if req.Paging.PageSize > 0 {
			limit = int(req.Paging.PageSize)
		}
		cursor = req.Paging.CursorToken
	}

	logs, nextCursor, err := s.usecase.ListAuditTrails(ctx, info.TenantID, req.ActorId, req.EventType, startTime, endTime, limit, cursor)
	if err != nil {
		return nil, err
	}

	var events []*pb.AuditLogEvent
	for _, l := range logs {
		events = append(events, &pb.AuditLogEvent{
			Id:          l.ID,
			TenantId:    l.TenantID,
			EventType:   l.EventType,
			ActorId:     l.ActorID,
			ActorType:   l.ActorType,
			ClientIp:    l.ClientIP,
			UserAgent:   l.UserAgent,
			PayloadJson: l.PayloadJSON,
			Timestamp:   timestamppb.New(l.Timestamp),
		})
	}

	return &pb.AuditQueryResponse{
		Events: events,
		Paging: &pb.PaginationResponse{
			NextPageToken: nextCursor,
		},
	}, nil
}
