package grpc

import (
	"context"
	"errors"
	"log/slog"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"zoikonex/order-management-provisioning/internal/brandselling"
	"zoikonex/order-management-provisioning/internal/catalogue"
	"zoikonex/order-management-provisioning/internal/delivery/grpc/pb"
	"zoikonex/order-management-provisioning/internal/domain/fulfilmentroute"
	"zoikonex/order-management-provisioning/internal/domain/provisioning"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	"zoikonex/order-management-provisioning/internal/usecase/fulfilmentgate"
	ucorder "zoikonex/order-management-provisioning/internal/usecase/order"
	ucprov "zoikonex/order-management-provisioning/internal/usecase/provisioning"
)

type orderGRPCServer struct {
	pb.UnimplementedOrderServiceServer
	uc     ucorder.OrderUsecase
	logger *slog.Logger
}

func NewOrderGRPCServer(uc ucorder.OrderUsecase, logger *slog.Logger) pb.OrderServiceServer {
	return &orderGRPCServer{uc: uc, logger: logger}
}

// Every method takes the tenant from authenticatedTenant (the principal
// TenantInterceptor verified), never from the request body. Brand likewise comes
// from the authenticated context, as the HTTP CreateOrder handler does.

func (s *orderGRPCServer) CreateOrder(ctx context.Context, req *pb.CreateOrderRequest) (*pb.CreateOrderResponse, error) {
	tenantID, err := authenticatedTenant(ctx, req.TenantId)
	if err != nil {
		return nil, err
	}
	o, err := s.uc.CreateOrder(ctx,
		"", tenantID, pgstore.GetBrandID(ctx), req.CustomerId, req.AccountId, req.SubscriberId,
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
	tenantID, err := authenticatedTenant(ctx, req.TenantId)
	if err != nil {
		return nil, err
	}
	o, err := s.uc.GetOrder(ctx, tenantID, req.OrderId)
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
	tenantID, err := authenticatedTenant(ctx, req.TenantId)
	if err != nil {
		return nil, err
	}
	switch req.Action {
	case "VALIDATE":
		err = s.uc.ValidateOrder(ctx, tenantID, req.OrderId)
	case "CONFIRM":
		err = s.uc.ConfirmOrder(ctx, tenantID, req.OrderId)
	case "START_PROVISIONING":
		err = s.uc.StartProvisioning(ctx, tenantID, req.OrderId)
	case "COMPLETE":
		err = s.uc.CompleteOrder(ctx, tenantID, req.OrderId)
	case "ACTIVATE":
		err = s.uc.ActivateOrder(ctx, tenantID, req.OrderId)
	case "FAIL":
		err = s.uc.FailOrder(ctx, tenantID, req.OrderId, req.Reason)
	case "CANCEL":
		err = s.uc.CancelOrder(ctx, tenantID, req.OrderId, req.Reason)
	default:
		return nil, status.Errorf(codes.InvalidArgument, "unknown action: %s", req.Action)
	}
	if err != nil {
		return nil, grpcErr(err)
	}
	o, err := s.uc.GetOrder(ctx, tenantID, req.OrderId)
	if err != nil {
		return nil, grpcErr(err)
	}
	if o == nil {
		return nil, status.Error(codes.NotFound, "order not found")
	}
	return &pb.UpdateOrderResponse{
		OrderId:   req.OrderId,
		Status:    o.Status,
		UpdatedAt: timestamppb.New(o.UpdatedAt),
	}, nil
}

func (s *orderGRPCServer) AddOrderItem(ctx context.Context, req *pb.AddOrderItemRequest) (*pb.AddOrderItemResponse, error) {
	tenantID, err := authenticatedTenant(ctx, req.TenantId)
	if err != nil {
		return nil, err
	}
	item, err := s.uc.AddOrderItem(ctx,
		tenantID, "", req.OrderId, req.ProductId, req.OfferId, req.CatalogVersionId,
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
	// ListOrderItemsRequest has no tenant field; the tenant is the principal's.
	tenantID, err := authenticatedTenant(ctx, "")
	if err != nil {
		return nil, err
	}
	items, err := s.uc.ListOrderItems(ctx, tenantID, req.OrderId)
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
	switch {
	case errors.Is(err, brandselling.ErrSetupIncomplete):
		return status.Error(codes.FailedPrecondition, brandselling.ErrSetupIncomplete.Error())
	case errors.Is(err, brandselling.ErrBrandNotFound):
		return status.Error(codes.FailedPrecondition, brandselling.ErrBrandNotFound.Error())
	case errors.Is(err, brandselling.ErrUnavailable):
		return status.Error(codes.Unavailable, brandselling.ErrUnavailable.Error())
	case errors.Is(err, catalogue.ErrNotSellable):
		return status.Error(codes.FailedPrecondition, catalogue.ErrNotSellable.Error())
	case errors.Is(err, catalogue.ErrNotInCatalogue):
		return status.Error(codes.FailedPrecondition, catalogue.ErrNotInCatalogue.Error())
	case errors.Is(err, catalogue.ErrSellabilityUnavailable):
		return status.Error(codes.Unavailable, catalogue.ErrSellabilityUnavailable.Error())
	case errors.Is(err, catalogue.ErrNotActive):
		return status.Error(codes.FailedPrecondition, catalogue.ErrNotActive.Error())
	case errors.Is(err, ucorder.ErrOrderNotFound), err.Error() == "order not found":
		return status.Error(codes.NotFound, err.Error())
	case errors.Is(err, ucorder.ErrMissingTenant), errors.Is(err, ucprov.ErrMissingTenant):
		return status.Error(codes.Unauthenticated, err.Error())
	case errors.Is(err, ucprov.ErrOrderPartyMismatch):
		return status.Error(codes.FailedPrecondition, err.Error())
	case errors.Is(err, ucprov.ErrSIMAssignmentRequiresOrder):
		return status.Error(codes.InvalidArgument, err.Error())
	case errors.Is(err, fulfilmentgate.ErrFulfilmentIncomplete), errors.Is(err, fulfilmentgate.ErrOrderItemsClosed):
		return status.Error(codes.FailedPrecondition, err.Error())
	case errors.Is(err, fulfilmentroute.ErrProductNotClassified), errors.Is(err, fulfilmentroute.ErrProductNotOnOrder),
		errors.Is(err, fulfilmentroute.ErrRoutingConflict), errors.Is(err, ucprov.ErrAPIFulfilmentRequired):
		return status.Error(codes.FailedPrecondition, err.Error())
	case errors.Is(err, fulfilmentroute.ErrProductRequired):
		return status.Error(codes.InvalidArgument, err.Error())
	case errors.Is(err, provisioning.ErrDuplicateProvisioning):
		return status.Error(codes.AlreadyExists, err.Error())
	case errors.Is(err, fulfilmentroute.ErrRoutingUnavailable):
		return status.Error(codes.Unavailable, fulfilmentroute.ErrRoutingUnavailable.Error())
	case errors.Is(err, fulfilmentroute.ErrInvalidPolicy):
		return status.Error(codes.Unavailable, fulfilmentroute.ErrInvalidPolicy.Error())
	case errors.Is(err, ucprov.ErrAPIFulfilmentUnavailable):
		return status.Error(codes.Unavailable, ucprov.ErrAPIFulfilmentUnavailable.Error())
	case errors.Is(err, ucprov.ErrAPIFulfilmentFailed):
		return status.Error(codes.Unavailable, ucprov.ErrAPIFulfilmentFailed.Error())
	case errors.Is(err, ucprov.ErrNoSubscriberOwnershipLookup):
		// Dependency outage, not a verdict on the subscriber; the joined cause is
		// not echoed.
		return status.Error(codes.Unavailable, ucprov.ErrNoSubscriberOwnershipLookup.Error())
	}
	return status.Error(codes.Internal, err.Error())
}
