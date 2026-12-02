package pb

import (
	"context"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// ─── Order ────────────────────────────────────────────────────────────────────

type CreateOrderRequest struct {
	TenantId         string `protobuf:"bytes,1,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	BrandId          string `protobuf:"bytes,2,opt,name=brand_id,json=brandId,proto3" json:"brand_id,omitempty"`
	CustomerId       string `protobuf:"bytes,3,opt,name=customer_id,json=customerId,proto3" json:"customer_id,omitempty"`
	AccountId        string `protobuf:"bytes,4,opt,name=account_id,json=accountId,proto3" json:"account_id,omitempty"`
	SubscriberId     string `protobuf:"bytes,5,opt,name=subscriber_id,json=subscriberId,proto3" json:"subscriber_id,omitempty"`
	OrderType        string `protobuf:"bytes,6,opt,name=order_type,json=orderType,proto3" json:"order_type,omitempty"`
	CatalogVersionId string `protobuf:"bytes,7,opt,name=catalog_version_id,json=catalogVersionId,proto3" json:"catalog_version_id,omitempty"`
	PolicyVersionId  string `protobuf:"bytes,8,opt,name=policy_version_id,json=policyVersionId,proto3" json:"policy_version_id,omitempty"`
	JurisdictionCode string `protobuf:"bytes,9,opt,name=jurisdiction_code,json=jurisdictionCode,proto3" json:"jurisdiction_code,omitempty"`
	CountryCode      string `protobuf:"bytes,10,opt,name=country_code,json=countryCode,proto3" json:"country_code,omitempty"`
	CurrencyCode     string `protobuf:"bytes,11,opt,name=currency_code,json=currencyCode,proto3" json:"currency_code,omitempty"`
	CorrelationId    string `protobuf:"bytes,12,opt,name=correlation_id,json=correlationId,proto3" json:"correlation_id,omitempty"`
	TraceId          string `protobuf:"bytes,13,opt,name=trace_id,json=traceId,proto3" json:"trace_id,omitempty"`
}

type CreateOrderResponse struct {
	OrderId   string                 `protobuf:"bytes,1,opt,name=order_id,json=orderId,proto3" json:"order_id,omitempty"`
	Status    string                 `protobuf:"bytes,2,opt,name=status,proto3" json:"status,omitempty"`
	CreatedAt *timestamppb.Timestamp `protobuf:"bytes,3,opt,name=created_at,json=createdAt,proto3" json:"created_at,omitempty"`
}

type GetOrderRequest struct {
	TenantId string `protobuf:"bytes,1,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	OrderId  string `protobuf:"bytes,2,opt,name=order_id,json=orderId,proto3" json:"order_id,omitempty"`
}

type GetOrderResponse struct {
	OrderId          string                 `protobuf:"bytes,1,opt,name=order_id,json=orderId,proto3" json:"order_id,omitempty"`
	TenantId         string                 `protobuf:"bytes,2,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	BrandId          string                 `protobuf:"bytes,3,opt,name=brand_id,json=brandId,proto3" json:"brand_id,omitempty"`
	CustomerId       string                 `protobuf:"bytes,4,opt,name=customer_id,json=customerId,proto3" json:"customer_id,omitempty"`
	AccountId        string                 `protobuf:"bytes,5,opt,name=account_id,json=accountId,proto3" json:"account_id,omitempty"`
	SubscriberId     string                 `protobuf:"bytes,6,opt,name=subscriber_id,json=subscriberId,proto3" json:"subscriber_id,omitempty"`
	OrderType        string                 `protobuf:"bytes,7,opt,name=order_type,json=orderType,proto3" json:"order_type,omitempty"`
	Status           string                 `protobuf:"bytes,8,opt,name=status,proto3" json:"status,omitempty"`
	CatalogVersionId string                 `protobuf:"bytes,9,opt,name=catalog_version_id,json=catalogVersionId,proto3" json:"catalog_version_id,omitempty"`
	JurisdictionCode string                 `protobuf:"bytes,10,opt,name=jurisdiction_code,json=jurisdictionCode,proto3" json:"jurisdiction_code,omitempty"`
	CurrencyCode     string                 `protobuf:"bytes,11,opt,name=currency_code,json=currencyCode,proto3" json:"currency_code,omitempty"`
	FailureReason    string                 `protobuf:"bytes,12,opt,name=failure_reason,json=failureReason,proto3" json:"failure_reason,omitempty"`
	CreatedAt        *timestamppb.Timestamp `protobuf:"bytes,13,opt,name=created_at,json=createdAt,proto3" json:"created_at,omitempty"`
	UpdatedAt        *timestamppb.Timestamp `protobuf:"bytes,14,opt,name=updated_at,json=updatedAt,proto3" json:"updated_at,omitempty"`
}

type UpdateOrderRequest struct {
	TenantId string `protobuf:"bytes,1,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	OrderId  string `protobuf:"bytes,2,opt,name=order_id,json=orderId,proto3" json:"order_id,omitempty"`
	Action   string `protobuf:"bytes,3,opt,name=action,proto3" json:"action,omitempty"`
	Reason   string `protobuf:"bytes,4,opt,name=reason,proto3" json:"reason,omitempty"`
}

type UpdateOrderResponse struct {
	OrderId   string                 `protobuf:"bytes,1,opt,name=order_id,json=orderId,proto3" json:"order_id,omitempty"`
	Status    string                 `protobuf:"bytes,2,opt,name=status,proto3" json:"status,omitempty"`
	UpdatedAt *timestamppb.Timestamp `protobuf:"bytes,3,opt,name=updated_at,json=updatedAt,proto3" json:"updated_at,omitempty"`
}

type AddOrderItemRequest struct {
	TenantId         string `protobuf:"bytes,1,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	OrderId          string `protobuf:"bytes,2,opt,name=order_id,json=orderId,proto3" json:"order_id,omitempty"`
	ProductId        string `protobuf:"bytes,3,opt,name=product_id,json=productId,proto3" json:"product_id,omitempty"`
	OfferId          string `protobuf:"bytes,4,opt,name=offer_id,json=offerId,proto3" json:"offer_id,omitempty"`
	CatalogVersionId string `protobuf:"bytes,5,opt,name=catalog_version_id,json=catalogVersionId,proto3" json:"catalog_version_id,omitempty"`
	Quantity         int32  `protobuf:"varint,6,opt,name=quantity,proto3" json:"quantity,omitempty"`
	// AmountMinorUnits: agreed price at order time — exact minor units per ADR-005
	AmountMinorUnits int64  `protobuf:"varint,7,opt,name=amount_minor_units,json=amountMinorUnits,proto3" json:"amount_minor_units,omitempty"`
	CurrencyCode     string `protobuf:"bytes,8,opt,name=currency_code,json=currencyCode,proto3" json:"currency_code,omitempty"`
}

type AddOrderItemResponse struct {
	OrderItemId string                 `protobuf:"bytes,1,opt,name=order_item_id,json=orderItemId,proto3" json:"order_item_id,omitempty"`
	CreatedAt   *timestamppb.Timestamp `protobuf:"bytes,2,opt,name=created_at,json=createdAt,proto3" json:"created_at,omitempty"`
}

type ListOrderItemsRequest struct {
	OrderId string `protobuf:"bytes,1,opt,name=order_id,json=orderId,proto3" json:"order_id,omitempty"`
}

type OrderItemProto struct {
	OrderItemId      string `protobuf:"bytes,1,opt,name=order_item_id,json=orderItemId,proto3" json:"order_item_id,omitempty"`
	OrderId          string `protobuf:"bytes,2,opt,name=order_id,json=orderId,proto3" json:"order_id,omitempty"`
	ProductId        string `protobuf:"bytes,3,opt,name=product_id,json=productId,proto3" json:"product_id,omitempty"`
	OfferId          string `protobuf:"bytes,4,opt,name=offer_id,json=offerId,proto3" json:"offer_id,omitempty"`
	CatalogVersionId string `protobuf:"bytes,5,opt,name=catalog_version_id,json=catalogVersionId,proto3" json:"catalog_version_id,omitempty"`
	Quantity         int32  `protobuf:"varint,6,opt,name=quantity,proto3" json:"quantity,omitempty"`
	AmountMinorUnits int64  `protobuf:"varint,7,opt,name=amount_minor_units,json=amountMinorUnits,proto3" json:"amount_minor_units,omitempty"`
	CurrencyCode     string `protobuf:"bytes,8,opt,name=currency_code,json=currencyCode,proto3" json:"currency_code,omitempty"`
	Status           string `protobuf:"bytes,9,opt,name=status,proto3" json:"status,omitempty"`
}

type ListOrderItemsResponse struct {
	Items []*OrderItemProto `protobuf:"bytes,1,rep,name=items,proto3" json:"items,omitempty"`
}

type OrderServiceServer interface {
	CreateOrder(context.Context, *CreateOrderRequest) (*CreateOrderResponse, error)
	GetOrder(context.Context, *GetOrderRequest) (*GetOrderResponse, error)
	UpdateOrder(context.Context, *UpdateOrderRequest) (*UpdateOrderResponse, error)
	AddOrderItem(context.Context, *AddOrderItemRequest) (*AddOrderItemResponse, error)
	ListOrderItems(context.Context, *ListOrderItemsRequest) (*ListOrderItemsResponse, error)
}

type UnimplementedOrderServiceServer struct{}

func (*UnimplementedOrderServiceServer) CreateOrder(context.Context, *CreateOrderRequest) (*CreateOrderResponse, error) {
	return nil, grpc.Errorf(grpc.Code(nil), "method CreateOrder not implemented")
}
func (*UnimplementedOrderServiceServer) GetOrder(context.Context, *GetOrderRequest) (*GetOrderResponse, error) {
	return nil, grpc.Errorf(grpc.Code(nil), "method GetOrder not implemented")
}
func (*UnimplementedOrderServiceServer) UpdateOrder(context.Context, *UpdateOrderRequest) (*UpdateOrderResponse, error) {
	return nil, grpc.Errorf(grpc.Code(nil), "method UpdateOrder not implemented")
}
func (*UnimplementedOrderServiceServer) AddOrderItem(context.Context, *AddOrderItemRequest) (*AddOrderItemResponse, error) {
	return nil, grpc.Errorf(grpc.Code(nil), "method AddOrderItem not implemented")
}
func (*UnimplementedOrderServiceServer) ListOrderItems(context.Context, *ListOrderItemsRequest) (*ListOrderItemsResponse, error) {
	return nil, grpc.Errorf(grpc.Code(nil), "method ListOrderItems not implemented")
}

func RegisterOrderServiceServer(s *grpc.Server, srv OrderServiceServer) {
	s.RegisterService(&_OrderService_serviceDesc, srv)
}

var _OrderService_serviceDesc = grpc.ServiceDesc{
	ServiceName: "zoikonex.ordering.v1.OrderService",
	HandlerType: (*OrderServiceServer)(nil),
	Methods: []grpc.MethodDesc{
		{MethodName: "CreateOrder", Handler: _OrderService_CreateOrder_Handler},
		{MethodName: "GetOrder", Handler: _OrderService_GetOrder_Handler},
		{MethodName: "UpdateOrder", Handler: _OrderService_UpdateOrder_Handler},
		{MethodName: "AddOrderItem", Handler: _OrderService_AddOrderItem_Handler},
		{MethodName: "ListOrderItems", Handler: _OrderService_ListOrderItems_Handler},
	},
	Streams: []grpc.StreamDesc{},
}

func _OrderService_CreateOrder_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(CreateOrderRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(OrderServiceServer).CreateOrder(ctx, in)
	}
	info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/zoikonex.ordering.v1.OrderService/CreateOrder"}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(OrderServiceServer).CreateOrder(ctx, req.(*CreateOrderRequest))
	}
	return interceptor(ctx, in, info, handler)
}
func _OrderService_GetOrder_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(GetOrderRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(OrderServiceServer).GetOrder(ctx, in)
	}
	info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/zoikonex.ordering.v1.OrderService/GetOrder"}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(OrderServiceServer).GetOrder(ctx, req.(*GetOrderRequest))
	}
	return interceptor(ctx, in, info, handler)
}
func _OrderService_UpdateOrder_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(UpdateOrderRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(OrderServiceServer).UpdateOrder(ctx, in)
	}
	info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/zoikonex.ordering.v1.OrderService/UpdateOrder"}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(OrderServiceServer).UpdateOrder(ctx, req.(*UpdateOrderRequest))
	}
	return interceptor(ctx, in, info, handler)
}
func _OrderService_AddOrderItem_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(AddOrderItemRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(OrderServiceServer).AddOrderItem(ctx, in)
	}
	info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/zoikonex.ordering.v1.OrderService/AddOrderItem"}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(OrderServiceServer).AddOrderItem(ctx, req.(*AddOrderItemRequest))
	}
	return interceptor(ctx, in, info, handler)
}
func _OrderService_ListOrderItems_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(ListOrderItemsRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(OrderServiceServer).ListOrderItems(ctx, in)
	}
	info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/zoikonex.ordering.v1.OrderService/ListOrderItems"}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(OrderServiceServer).ListOrderItems(ctx, req.(*ListOrderItemsRequest))
	}
	return interceptor(ctx, in, info, handler)
}

// ─── Provisioning ─────────────────────────────────────────────────────────────

type CreateProvisioningRequest struct {
	TenantId         string `protobuf:"bytes,1,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	BrandId          string `protobuf:"bytes,2,opt,name=brand_id,json=brandId,proto3" json:"brand_id,omitempty"`
	OrderId          string `protobuf:"bytes,3,opt,name=order_id,json=orderId,proto3" json:"order_id,omitempty"`
	CustomerId       string `protobuf:"bytes,4,opt,name=customer_id,json=customerId,proto3" json:"customer_id,omitempty"`
	AccountId        string `protobuf:"bytes,5,opt,name=account_id,json=accountId,proto3" json:"account_id,omitempty"`
	SubscriberId     string `protobuf:"bytes,6,opt,name=subscriber_id,json=subscriberId,proto3" json:"subscriber_id,omitempty"`
	ProductId        string `protobuf:"bytes,7,opt,name=product_id,json=productId,proto3" json:"product_id,omitempty"`
	NetworkIdentity  string `protobuf:"bytes,8,opt,name=network_identity,json=networkIdentity,proto3" json:"network_identity,omitempty"`
	ServiceType      string `protobuf:"bytes,9,opt,name=service_type,json=serviceType,proto3" json:"service_type,omitempty"`
	JurisdictionCode string `protobuf:"bytes,10,opt,name=jurisdiction_code,json=jurisdictionCode,proto3" json:"jurisdiction_code,omitempty"`
	CorrelationId    string `protobuf:"bytes,11,opt,name=correlation_id,json=correlationId,proto3" json:"correlation_id,omitempty"`
	TraceId          string `protobuf:"bytes,12,opt,name=trace_id,json=traceId,proto3" json:"trace_id,omitempty"`
}

type CreateProvisioningResponse struct {
	ProvisioningId string                 `protobuf:"bytes,1,opt,name=provisioning_id,json=provisioningId,proto3" json:"provisioning_id,omitempty"`
	Status         string                 `protobuf:"bytes,2,opt,name=status,proto3" json:"status,omitempty"`
	CreatedAt      *timestamppb.Timestamp `protobuf:"bytes,3,opt,name=created_at,json=createdAt,proto3" json:"created_at,omitempty"`
}

type GetProvisioningRequest struct {
	TenantId       string `protobuf:"bytes,1,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	ProvisioningId string `protobuf:"bytes,2,opt,name=provisioning_id,json=provisioningId,proto3" json:"provisioning_id,omitempty"`
}

type GetProvisioningResponse struct {
	ProvisioningId  string                 `protobuf:"bytes,1,opt,name=provisioning_id,json=provisioningId,proto3" json:"provisioning_id,omitempty"`
	OrderId         string                 `protobuf:"bytes,2,opt,name=order_id,json=orderId,proto3" json:"order_id,omitempty"`
	TenantId        string                 `protobuf:"bytes,3,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	CustomerId      string                 `protobuf:"bytes,4,opt,name=customer_id,json=customerId,proto3" json:"customer_id,omitempty"`
	ProductId       string                 `protobuf:"bytes,5,opt,name=product_id,json=productId,proto3" json:"product_id,omitempty"`
	NetworkIdentity string                 `protobuf:"bytes,6,opt,name=network_identity,json=networkIdentity,proto3" json:"network_identity,omitempty"`
	ServiceType     string                 `protobuf:"bytes,7,opt,name=service_type,json=serviceType,proto3" json:"service_type,omitempty"`
	Status          string                 `protobuf:"bytes,8,opt,name=status,proto3" json:"status,omitempty"`
	FailureReason   string                 `protobuf:"bytes,9,opt,name=failure_reason,json=failureReason,proto3" json:"failure_reason,omitempty"`
	ProviderRef     string                 `protobuf:"bytes,10,opt,name=provider_ref,json=providerRef,proto3" json:"provider_ref,omitempty"`
	CreatedAt       *timestamppb.Timestamp `protobuf:"bytes,11,opt,name=created_at,json=createdAt,proto3" json:"created_at,omitempty"`
	UpdatedAt       *timestamppb.Timestamp `protobuf:"bytes,12,opt,name=updated_at,json=updatedAt,proto3" json:"updated_at,omitempty"`
}

type UpdateProvisioningRequest struct {
	TenantId        string `protobuf:"bytes,1,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	ProvisioningId  string `protobuf:"bytes,2,opt,name=provisioning_id,json=provisioningId,proto3" json:"provisioning_id,omitempty"`
	Action          string `protobuf:"bytes,3,opt,name=action,proto3" json:"action,omitempty"`
	ProviderRef     string `protobuf:"bytes,4,opt,name=provider_ref,json=providerRef,proto3" json:"provider_ref,omitempty"`
	NetworkIdentity string `protobuf:"bytes,5,opt,name=network_identity,json=networkIdentity,proto3" json:"network_identity,omitempty"`
	Reason          string `protobuf:"bytes,6,opt,name=reason,proto3" json:"reason,omitempty"`
}

type UpdateProvisioningResponse struct {
	ProvisioningId string                 `protobuf:"bytes,1,opt,name=provisioning_id,json=provisioningId,proto3" json:"provisioning_id,omitempty"`
	Status         string                 `protobuf:"bytes,2,opt,name=status,proto3" json:"status,omitempty"`
	UpdatedAt      *timestamppb.Timestamp `protobuf:"bytes,3,opt,name=updated_at,json=updatedAt,proto3" json:"updated_at,omitempty"`
}

type ProvisioningServiceServer interface {
	CreateProvisioning(context.Context, *CreateProvisioningRequest) (*CreateProvisioningResponse, error)
	GetProvisioning(context.Context, *GetProvisioningRequest) (*GetProvisioningResponse, error)
	UpdateProvisioning(context.Context, *UpdateProvisioningRequest) (*UpdateProvisioningResponse, error)
}

type UnimplementedProvisioningServiceServer struct{}

func (*UnimplementedProvisioningServiceServer) CreateProvisioning(context.Context, *CreateProvisioningRequest) (*CreateProvisioningResponse, error) {
	return nil, grpc.Errorf(grpc.Code(nil), "method CreateProvisioning not implemented")
}
func (*UnimplementedProvisioningServiceServer) GetProvisioning(context.Context, *GetProvisioningRequest) (*GetProvisioningResponse, error) {
	return nil, grpc.Errorf(grpc.Code(nil), "method GetProvisioning not implemented")
}
func (*UnimplementedProvisioningServiceServer) UpdateProvisioning(context.Context, *UpdateProvisioningRequest) (*UpdateProvisioningResponse, error) {
	return nil, grpc.Errorf(grpc.Code(nil), "method UpdateProvisioning not implemented")
}

func RegisterProvisioningServiceServer(s *grpc.Server, srv ProvisioningServiceServer) {
	s.RegisterService(&_ProvisioningService_serviceDesc, srv)
}

var _ProvisioningService_serviceDesc = grpc.ServiceDesc{
	ServiceName: "zoikonex.ordering.v1.ProvisioningService",
	HandlerType: (*ProvisioningServiceServer)(nil),
	Methods: []grpc.MethodDesc{
		{MethodName: "CreateProvisioning", Handler: _ProvisioningService_CreateProvisioning_Handler},
		{MethodName: "GetProvisioning", Handler: _ProvisioningService_GetProvisioning_Handler},
		{MethodName: "UpdateProvisioning", Handler: _ProvisioningService_UpdateProvisioning_Handler},
	},
	Streams: []grpc.StreamDesc{},
}

func _ProvisioningService_CreateProvisioning_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(CreateProvisioningRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(ProvisioningServiceServer).CreateProvisioning(ctx, in)
	}
	info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/zoikonex.ordering.v1.ProvisioningService/CreateProvisioning"}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(ProvisioningServiceServer).CreateProvisioning(ctx, req.(*CreateProvisioningRequest))
	}
	return interceptor(ctx, in, info, handler)
}
func _ProvisioningService_GetProvisioning_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(GetProvisioningRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(ProvisioningServiceServer).GetProvisioning(ctx, in)
	}
	info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/zoikonex.ordering.v1.ProvisioningService/GetProvisioning"}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(ProvisioningServiceServer).GetProvisioning(ctx, req.(*GetProvisioningRequest))
	}
	return interceptor(ctx, in, info, handler)
}
func _ProvisioningService_UpdateProvisioning_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(UpdateProvisioningRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(ProvisioningServiceServer).UpdateProvisioning(ctx, in)
	}
	info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/zoikonex.ordering.v1.ProvisioningService/UpdateProvisioning"}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(ProvisioningServiceServer).UpdateProvisioning(ctx, req.(*UpdateProvisioningRequest))
	}
	return interceptor(ctx, in, info, handler)
}

// ─── SIM ──────────────────────────────────────────────────────────────────────

type AddSIMRequest struct {
	TenantId         string `protobuf:"bytes,1,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	BrandId          string `protobuf:"bytes,2,opt,name=brand_id,json=brandId,proto3" json:"brand_id,omitempty"`
	Iccid            string `protobuf:"bytes,3,opt,name=iccid,proto3" json:"iccid,omitempty"`
	Eid              string `protobuf:"bytes,4,opt,name=eid,proto3" json:"eid,omitempty"`
	Imsi             string `protobuf:"bytes,5,opt,name=imsi,proto3" json:"imsi,omitempty"`
	Msisdn           string `protobuf:"bytes,6,opt,name=msisdn,proto3" json:"msisdn,omitempty"`
	SimType          string `protobuf:"bytes,7,opt,name=sim_type,json=simType,proto3" json:"sim_type,omitempty"`
	JurisdictionCode string `protobuf:"bytes,8,opt,name=jurisdiction_code,json=jurisdictionCode,proto3" json:"jurisdiction_code,omitempty"`
	CorrelationId    string `protobuf:"bytes,9,opt,name=correlation_id,json=correlationId,proto3" json:"correlation_id,omitempty"`
	TraceId          string `protobuf:"bytes,10,opt,name=trace_id,json=traceId,proto3" json:"trace_id,omitempty"`
}

type AddSIMResponse struct {
	SimId     string                 `protobuf:"bytes,1,opt,name=sim_id,json=simId,proto3" json:"sim_id,omitempty"`
	Status    string                 `protobuf:"bytes,2,opt,name=status,proto3" json:"status,omitempty"`
	CreatedAt *timestamppb.Timestamp `protobuf:"bytes,3,opt,name=created_at,json=createdAt,proto3" json:"created_at,omitempty"`
}

type GetSIMRequest struct {
	TenantId string `protobuf:"bytes,1,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	SimId    string `protobuf:"bytes,2,opt,name=sim_id,json=simId,proto3" json:"sim_id,omitempty"`
}

type GetSIMResponse struct {
	SimId              string                 `protobuf:"bytes,1,opt,name=sim_id,json=simId,proto3" json:"sim_id,omitempty"`
	TenantId           string                 `protobuf:"bytes,2,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	Iccid              string                 `protobuf:"bytes,3,opt,name=iccid,proto3" json:"iccid,omitempty"`
	Eid                string                 `protobuf:"bytes,4,opt,name=eid,proto3" json:"eid,omitempty"`
	Imsi               string                 `protobuf:"bytes,5,opt,name=imsi,proto3" json:"imsi,omitempty"`
	Msisdn             string                 `protobuf:"bytes,6,opt,name=msisdn,proto3" json:"msisdn,omitempty"`
	SimType            string                 `protobuf:"bytes,7,opt,name=sim_type,json=simType,proto3" json:"sim_type,omitempty"`
	Status             string                 `protobuf:"bytes,8,opt,name=status,proto3" json:"status,omitempty"`
	AssignedCustomerId string                 `protobuf:"bytes,9,opt,name=assigned_customer_id,json=assignedCustomerId,proto3" json:"assigned_customer_id,omitempty"`
	AssignedAccountId  string                 `protobuf:"bytes,10,opt,name=assigned_account_id,json=assignedAccountId,proto3" json:"assigned_account_id,omitempty"`
	ProvisioningId     string                 `protobuf:"bytes,11,opt,name=provisioning_id,json=provisioningId,proto3" json:"provisioning_id,omitempty"`
	CreatedAt          *timestamppb.Timestamp `protobuf:"bytes,12,opt,name=created_at,json=createdAt,proto3" json:"created_at,omitempty"`
	UpdatedAt          *timestamppb.Timestamp `protobuf:"bytes,13,opt,name=updated_at,json=updatedAt,proto3" json:"updated_at,omitempty"`
}

type UpdateSIMRequest struct {
	TenantId     string `protobuf:"bytes,1,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	SimId        string `protobuf:"bytes,2,opt,name=sim_id,json=simId,proto3" json:"sim_id,omitempty"`
	Action       string `protobuf:"bytes,3,opt,name=action,proto3" json:"action,omitempty"`
	CustomerId   string `protobuf:"bytes,4,opt,name=customer_id,json=customerId,proto3" json:"customer_id,omitempty"`
	AccountId    string `protobuf:"bytes,5,opt,name=account_id,json=accountId,proto3" json:"account_id,omitempty"`
	SubscriberId string `protobuf:"bytes,6,opt,name=subscriber_id,json=subscriberId,proto3" json:"subscriber_id,omitempty"`
	OrderId      string `protobuf:"bytes,7,opt,name=order_id,json=orderId,proto3" json:"order_id,omitempty"`
	Msisdn       string `protobuf:"bytes,8,opt,name=msisdn,proto3" json:"msisdn,omitempty"`
	Reason       string `protobuf:"bytes,9,opt,name=reason,proto3" json:"reason,omitempty"`
}

type UpdateSIMResponse struct {
	SimId     string                 `protobuf:"bytes,1,opt,name=sim_id,json=simId,proto3" json:"sim_id,omitempty"`
	Status    string                 `protobuf:"bytes,2,opt,name=status,proto3" json:"status,omitempty"`
	UpdatedAt *timestamppb.Timestamp `protobuf:"bytes,3,opt,name=updated_at,json=updatedAt,proto3" json:"updated_at,omitempty"`
}

type SIMServiceServer interface {
	AddSIM(context.Context, *AddSIMRequest) (*AddSIMResponse, error)
	GetSIM(context.Context, *GetSIMRequest) (*GetSIMResponse, error)
	UpdateSIM(context.Context, *UpdateSIMRequest) (*UpdateSIMResponse, error)
}

type UnimplementedSIMServiceServer struct{}

func (*UnimplementedSIMServiceServer) AddSIM(context.Context, *AddSIMRequest) (*AddSIMResponse, error) {
	return nil, grpc.Errorf(grpc.Code(nil), "method AddSIM not implemented")
}
func (*UnimplementedSIMServiceServer) GetSIM(context.Context, *GetSIMRequest) (*GetSIMResponse, error) {
	return nil, grpc.Errorf(grpc.Code(nil), "method GetSIM not implemented")
}
func (*UnimplementedSIMServiceServer) UpdateSIM(context.Context, *UpdateSIMRequest) (*UpdateSIMResponse, error) {
	return nil, grpc.Errorf(grpc.Code(nil), "method UpdateSIM not implemented")
}

func RegisterSIMServiceServer(s *grpc.Server, srv SIMServiceServer) {
	s.RegisterService(&_SIMService_serviceDesc, srv)
}

var _SIMService_serviceDesc = grpc.ServiceDesc{
	ServiceName: "zoikonex.ordering.v1.SIMService",
	HandlerType: (*SIMServiceServer)(nil),
	Methods: []grpc.MethodDesc{
		{MethodName: "AddSIM", Handler: _SIMService_AddSIM_Handler},
		{MethodName: "GetSIM", Handler: _SIMService_GetSIM_Handler},
		{MethodName: "UpdateSIM", Handler: _SIMService_UpdateSIM_Handler},
	},
	Streams: []grpc.StreamDesc{},
}

func _SIMService_AddSIM_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(AddSIMRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(SIMServiceServer).AddSIM(ctx, in)
	}
	info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/zoikonex.ordering.v1.SIMService/AddSIM"}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(SIMServiceServer).AddSIM(ctx, req.(*AddSIMRequest))
	}
	return interceptor(ctx, in, info, handler)
}
func _SIMService_GetSIM_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(GetSIMRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(SIMServiceServer).GetSIM(ctx, in)
	}
	info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/zoikonex.ordering.v1.SIMService/GetSIM"}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(SIMServiceServer).GetSIM(ctx, req.(*GetSIMRequest))
	}
	return interceptor(ctx, in, info, handler)
}
func _SIMService_UpdateSIM_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(UpdateSIMRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(SIMServiceServer).UpdateSIM(ctx, in)
	}
	info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/zoikonex.ordering.v1.SIMService/UpdateSIM"}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(SIMServiceServer).UpdateSIM(ctx, req.(*UpdateSIMRequest))
	}
	return interceptor(ctx, in, info, handler)
}
