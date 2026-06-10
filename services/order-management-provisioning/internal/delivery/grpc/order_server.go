package grpc

import (
	"context"
	"errors"
	"log/slog"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"zoikonex/order-management-provisioning/internal/delivery/grpc/pb"
	ucorder "zoikonex/order-management-provisioning/internal/usecase/order"
)

type orderGRPCServer struct {
	pb.UnimplementedOrderServiceServer
	uc     ucorder.OrderUsecase
	logger *slog.Logger
}

func NewOrderGRPCServer(uc ucorder.OrderUsecase, logger *slog.Logger) pb.OrderServiceServer {
	return &orderGRPCServer{uc: uc, logger: logger}
}

func (s *orderGRPCServer) CreateOrder(ctx context.Context, req *pb.CreateOrderRequest) (*pb.CreateOrderResponse, error) {
	o, err := s.uc.CreateOrder(ctx,
		"", req.TenantId, req.BrandId, req.CustomerId, req.AccountId, req.SubscriberId,
		req.OrderType, req.CatalogVersionId, req.PolicyVersionId, req.JurisdictionCode,
		req.CountryCode, req.CurrencyCode, req.CorrelationId, req.TraceId,
	)
	if err != nil {
		return nil, grpcErr(err)
	}
	return &pb.CreateOrderResponse{
		OrderId:   o.OrderID,
		Status:    o.Status,
		CreatedAt: timestamppb.New(o.CreatedAt),
	}, nil
}

func (s *orderGRPCServer) GetOrder(ctx context.Context, req *pb.GetOrderRequest) (*pb.GetOrderResponse, error) {
	o, err := s.uc.GetOrder(ctx, req.TenantId, req.OrderId)
	if err != nil {
		return nil, grpcErr(err)
	}
	if o == nil {
		return nil, status.Error(codes.NotFound, "order not found")
	}
	return &pb.GetOrderResponse{
		OrderId:          o.OrderID,
		TenantId:         o.TenantID,
		BrandId:          o.BrandID,
		CustomerId:       o.CustomerID,
		AccountId:        o.AccountID,
		SubscriberId:     o.SubscriberID,
		OrderType:        o.OrderType,
		Status:           o.Status,
		CatalogVersionId: o.CatalogVersionID,
		JurisdictionCode: o.JurisdictionCode,
		CurrencyCode:     o.CurrencyCode,
		FailureReason:    o.FailureReason,
		CreatedAt:        timestamppb.New(o.CreatedAt),
		UpdatedAt:        timestamppb.New(o.UpdatedAt),
	}, nil
}

func (s *orderGRPCServer) UpdateOrder(ctx context.Context, req *pb.UpdateOrderRequest) (*pb.UpdateOrderResponse, error) {
	var err error
	switch req.Action {
	case "VALIDATE":
		err = s.uc.ValidateOrder(ctx, req.TenantId, req.OrderId)
	case "CONFIRM":
		err = s.uc.ConfirmOrder(ctx, req.TenantId, req.OrderId)
	case "START_PROVISIONING":
		err = s.uc.StartProvisioning(ctx, req.TenantId, req.OrderId)
	case "COMPLETE":
		err = s.uc.CompleteOrder(ctx, req.TenantId, req.OrderId)
	case "ACTIVATE":
		err = s.uc.ActivateOrder(ctx, req.TenantId, req.OrderId)
	case "FAIL":
		err = s.uc.FailOrder(ctx, req.TenantId, req.OrderId, req.Reason)
	case "CANCEL":
		err = s.uc.CancelOrder(ctx, req.TenantId, req.OrderId, req.Reason)
	default:
		return nil, status.Errorf(codes.InvalidArgument, "unknown action: %s", req.Action)
	}
	if err != nil {
		return nil, grpcErr(err)
	}
	o, err := s.uc.GetOrder(ctx, req.TenantId, req.OrderId)
	if err != nil {
		return nil, grpcErr(err)
	}
	return &pb.UpdateOrderResponse{
		OrderId:   req.OrderId,
		Status:    o.Status,
		UpdatedAt: timestamppb.New(o.UpdatedAt),
	}, nil
}

func (s *orderGRPCServer) AddOrderItem(ctx context.Context, req *pb.AddOrderItemRequest) (*pb.AddOrderItemResponse, error) {
	item, err := s.uc.AddOrderItem(ctx,
		"", req.OrderId, req.ProductId, req.OfferId, req.CatalogVersionId,
		req.CurrencyCode, "", "",
		int(req.Quantity), req.AmountMinorUnits,
	)
	if err != nil {
		return nil, grpcErr(err)
	}
	return &pb.AddOrderItemResponse{
		OrderItemId: item.OrderItemID,
		CreatedAt:   timestamppb.New(item.CreatedAt),
	}, nil
}

func (s *orderGRPCServer) ListOrderItems(ctx context.Context, req *pb.ListOrderItemsRequest) (*pb.ListOrderItemsResponse, error) {
	items, err := s.uc.ListOrderItems(ctx, req.OrderId)
	if err != nil {
		return nil, grpcErr(err)
	}
	protos := make([]*pb.OrderItemProto, 0, len(items))
	for _, i := range items {
		protos = append(protos, &pb.OrderItemProto{
			OrderItemId:      i.OrderItemID,
			OrderId:          i.OrderID,
			ProductId:        i.ProductID,
			OfferId:          i.OfferID,
			CatalogVersionId: i.CatalogVersionID,
			Quantity:         int32(i.Quantity),
			AmountMinorUnits: i.AmountMinorUnits,
			CurrencyCode:     i.CurrencyCode,
			Status:           i.Status,
		})
	}
	return &pb.ListOrderItemsResponse{Items: protos}, nil
}

func grpcErr(err error) error {
	if errors.Is(err, errors.New("order not found")) || err != nil && err.Error() == "order not found" {
		return status.Error(codes.NotFound, err.Error())
	}
	return status.Error(codes.Internal, err.Error())
}
