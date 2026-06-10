package pb

import (
	"context"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// ─── Product ──────────────────────────────────────────────────────────────────

type CreateProductRequest struct {
	TenantId         string `protobuf:"bytes,1,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	BrandId          string `protobuf:"bytes,2,opt,name=brand_id,json=brandId,proto3" json:"brand_id,omitempty"`
	CountryCode      string `protobuf:"bytes,3,opt,name=country_code,json=countryCode,proto3" json:"country_code,omitempty"`
	JurisdictionCode string `protobuf:"bytes,4,opt,name=jurisdiction_code,json=jurisdictionCode,proto3" json:"jurisdiction_code,omitempty"`
	ProductName      string `protobuf:"bytes,5,opt,name=product_name,json=productName,proto3" json:"product_name,omitempty"`
	ProductType      string `protobuf:"bytes,6,opt,name=product_type,json=productType,proto3" json:"product_type,omitempty"`
	ChargingModel    string `protobuf:"bytes,7,opt,name=charging_model,json=chargingModel,proto3" json:"charging_model,omitempty"`
	ChargeStructure  string `protobuf:"bytes,8,opt,name=charge_structure,json=chargeStructure,proto3" json:"charge_structure,omitempty"`
	CurrencyCode     string `protobuf:"bytes,9,opt,name=currency_code,json=currencyCode,proto3" json:"currency_code,omitempty"`
	TaxCategory      string `protobuf:"bytes,10,opt,name=tax_category,json=taxCategory,proto3" json:"tax_category,omitempty"`
	CatalogVersionId string `protobuf:"bytes,11,opt,name=catalog_version_id,json=catalogVersionId,proto3" json:"catalog_version_id,omitempty"`
	PolicyVersionId  string `protobuf:"bytes,12,opt,name=policy_version_id,json=policyVersionId,proto3" json:"policy_version_id,omitempty"`
}

type CreateProductResponse struct {
	ProductId string                 `protobuf:"bytes,1,opt,name=product_id,json=productId,proto3" json:"product_id,omitempty"`
	Status    string                 `protobuf:"bytes,2,opt,name=status,proto3" json:"status,omitempty"`
	CreatedAt *timestamppb.Timestamp `protobuf:"bytes,3,opt,name=created_at,json=createdAt,proto3" json:"created_at,omitempty"`
}

type GetProductRequest struct {
	TenantId  string `protobuf:"bytes,1,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	ProductId string `protobuf:"bytes,2,opt,name=product_id,json=productId,proto3" json:"product_id,omitempty"`
}

type GetProductResponse struct {
	ProductId        string `protobuf:"bytes,1,opt,name=product_id,json=productId,proto3" json:"product_id,omitempty"`
	TenantId         string `protobuf:"bytes,2,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	BrandId          string `protobuf:"bytes,3,opt,name=brand_id,json=brandId,proto3" json:"brand_id,omitempty"`
	ProductName      string `protobuf:"bytes,4,opt,name=product_name,json=productName,proto3" json:"product_name,omitempty"`
	ProductType      string `protobuf:"bytes,5,opt,name=product_type,json=productType,proto3" json:"product_type,omitempty"`
	ChargingModel    string `protobuf:"bytes,6,opt,name=charging_model,json=chargingModel,proto3" json:"charging_model,omitempty"`
	ChargeStructure  string `protobuf:"bytes,7,opt,name=charge_structure,json=chargeStructure,proto3" json:"charge_structure,omitempty"`
	CurrencyCode     string `protobuf:"bytes,8,opt,name=currency_code,json=currencyCode,proto3" json:"currency_code,omitempty"`
	TaxCategory      string `protobuf:"bytes,9,opt,name=tax_category,json=taxCategory,proto3" json:"tax_category,omitempty"`
	Status           string `protobuf:"bytes,10,opt,name=status,proto3" json:"status,omitempty"`
	CatalogVersionId string `protobuf:"bytes,11,opt,name=catalog_version_id,json=catalogVersionId,proto3" json:"catalog_version_id,omitempty"`
}

type UpdateProductRequest struct {
	TenantId  string `protobuf:"bytes,1,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	ProductId string `protobuf:"bytes,2,opt,name=product_id,json=productId,proto3" json:"product_id,omitempty"`
	Action    string `protobuf:"bytes,3,opt,name=action,proto3" json:"action,omitempty"`
	Reason    string `protobuf:"bytes,4,opt,name=reason,proto3" json:"reason,omitempty"`
}

type UpdateProductResponse struct {
	ProductId string                 `protobuf:"bytes,1,opt,name=product_id,json=productId,proto3" json:"product_id,omitempty"`
	Status    string                 `protobuf:"bytes,2,opt,name=status,proto3" json:"status,omitempty"`
	UpdatedAt *timestamppb.Timestamp `protobuf:"bytes,3,opt,name=updated_at,json=updatedAt,proto3" json:"updated_at,omitempty"`
}

type ProductServiceServer interface {
	CreateProduct(context.Context, *CreateProductRequest) (*CreateProductResponse, error)
	GetProduct(context.Context, *GetProductRequest) (*GetProductResponse, error)
	UpdateProduct(context.Context, *UpdateProductRequest) (*UpdateProductResponse, error)
}

type UnimplementedProductServiceServer struct{}

func (*UnimplementedProductServiceServer) CreateProduct(context.Context, *CreateProductRequest) (*CreateProductResponse, error) {
	return nil, grpc.Errorf(grpc.Code(nil), "method CreateProduct not implemented")
}
func (*UnimplementedProductServiceServer) GetProduct(context.Context, *GetProductRequest) (*GetProductResponse, error) {
	return nil, grpc.Errorf(grpc.Code(nil), "method GetProduct not implemented")
}
func (*UnimplementedProductServiceServer) UpdateProduct(context.Context, *UpdateProductRequest) (*UpdateProductResponse, error) {
	return nil, grpc.Errorf(grpc.Code(nil), "method UpdateProduct not implemented")
}

func RegisterProductServiceServer(s *grpc.Server, srv ProductServiceServer) {
	s.RegisterService(&_ProductService_serviceDesc, srv)
}

var _ProductService_serviceDesc = grpc.ServiceDesc{
	ServiceName: "zoikonex.catalogue.v1.ProductService",
	HandlerType: (*ProductServiceServer)(nil),
	Methods: []grpc.MethodDesc{
		{MethodName: "CreateProduct", Handler: _ProductService_CreateProduct_Handler},
		{MethodName: "GetProduct", Handler: _ProductService_GetProduct_Handler},
		{MethodName: "UpdateProduct", Handler: _ProductService_UpdateProduct_Handler},
	},
	Streams: []grpc.StreamDesc{},
}

func _ProductService_CreateProduct_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, _ grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(CreateProductRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	return srv.(ProductServiceServer).CreateProduct(ctx, in)
}
func _ProductService_GetProduct_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, _ grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(GetProductRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	return srv.(ProductServiceServer).GetProduct(ctx, in)
}
func _ProductService_UpdateProduct_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, _ grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(UpdateProductRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	return srv.(ProductServiceServer).UpdateProduct(ctx, in)
}

// ─── Offer ────────────────────────────────────────────────────────────────────

type CreateOfferRequest struct {
	TenantId         string `protobuf:"bytes,1,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	BrandId          string `protobuf:"bytes,2,opt,name=brand_id,json=brandId,proto3" json:"brand_id,omitempty"`
	ProductId        string `protobuf:"bytes,3,opt,name=product_id,json=productId,proto3" json:"product_id,omitempty"`
	CountryCode      string `protobuf:"bytes,4,opt,name=country_code,json=countryCode,proto3" json:"country_code,omitempty"`
	JurisdictionCode string `protobuf:"bytes,5,opt,name=jurisdiction_code,json=jurisdictionCode,proto3" json:"jurisdiction_code,omitempty"`
	OfferName        string `protobuf:"bytes,6,opt,name=offer_name,json=offerName,proto3" json:"offer_name,omitempty"`
	Description      string `protobuf:"bytes,7,opt,name=description,proto3" json:"description,omitempty"`
	ValidityDays     int32  `protobuf:"varint,8,opt,name=validity_days,json=validityDays,proto3" json:"validity_days,omitempty"`
	CatalogVersionId string `protobuf:"bytes,9,opt,name=catalog_version_id,json=catalogVersionId,proto3" json:"catalog_version_id,omitempty"`
}

type CreateOfferResponse struct {
	OfferId   string                 `protobuf:"bytes,1,opt,name=offer_id,json=offerId,proto3" json:"offer_id,omitempty"`
	Status    string                 `protobuf:"bytes,2,opt,name=status,proto3" json:"status,omitempty"`
	CreatedAt *timestamppb.Timestamp `protobuf:"bytes,3,opt,name=created_at,json=createdAt,proto3" json:"created_at,omitempty"`
}

type GetOfferRequest struct {
	TenantId string `protobuf:"bytes,1,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	OfferId  string `protobuf:"bytes,2,opt,name=offer_id,json=offerId,proto3" json:"offer_id,omitempty"`
}

type GetOfferResponse struct {
	OfferId      string `protobuf:"bytes,1,opt,name=offer_id,json=offerId,proto3" json:"offer_id,omitempty"`
	ProductId    string `protobuf:"bytes,2,opt,name=product_id,json=productId,proto3" json:"product_id,omitempty"`
	TenantId     string `protobuf:"bytes,3,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	OfferName    string `protobuf:"bytes,4,opt,name=offer_name,json=offerName,proto3" json:"offer_name,omitempty"`
	Description  string `protobuf:"bytes,5,opt,name=description,proto3" json:"description,omitempty"`
	ValidityDays int32  `protobuf:"varint,6,opt,name=validity_days,json=validityDays,proto3" json:"validity_days,omitempty"`
	Status       string `protobuf:"bytes,7,opt,name=status,proto3" json:"status,omitempty"`
}

type UpdateOfferRequest struct {
	TenantId string `protobuf:"bytes,1,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	OfferId  string `protobuf:"bytes,2,opt,name=offer_id,json=offerId,proto3" json:"offer_id,omitempty"`
	Action   string `protobuf:"bytes,3,opt,name=action,proto3" json:"action,omitempty"`
	Reason   string `protobuf:"bytes,4,opt,name=reason,proto3" json:"reason,omitempty"`
}

type UpdateOfferResponse struct {
	OfferId   string                 `protobuf:"bytes,1,opt,name=offer_id,json=offerId,proto3" json:"offer_id,omitempty"`
	Status    string                 `protobuf:"bytes,2,opt,name=status,proto3" json:"status,omitempty"`
	UpdatedAt *timestamppb.Timestamp `protobuf:"bytes,3,opt,name=updated_at,json=updatedAt,proto3" json:"updated_at,omitempty"`
}

type OfferServiceServer interface {
	CreateOffer(context.Context, *CreateOfferRequest) (*CreateOfferResponse, error)
	GetOffer(context.Context, *GetOfferRequest) (*GetOfferResponse, error)
	UpdateOffer(context.Context, *UpdateOfferRequest) (*UpdateOfferResponse, error)
}

type UnimplementedOfferServiceServer struct{}

func (*UnimplementedOfferServiceServer) CreateOffer(context.Context, *CreateOfferRequest) (*CreateOfferResponse, error) {
	return nil, grpc.Errorf(grpc.Code(nil), "method CreateOffer not implemented")
}
func (*UnimplementedOfferServiceServer) GetOffer(context.Context, *GetOfferRequest) (*GetOfferResponse, error) {
	return nil, grpc.Errorf(grpc.Code(nil), "method GetOffer not implemented")
}
func (*UnimplementedOfferServiceServer) UpdateOffer(context.Context, *UpdateOfferRequest) (*UpdateOfferResponse, error) {
	return nil, grpc.Errorf(grpc.Code(nil), "method UpdateOffer not implemented")
}

func RegisterOfferServiceServer(s *grpc.Server, srv OfferServiceServer) {
	s.RegisterService(&_OfferService_serviceDesc, srv)
}

var _OfferService_serviceDesc = grpc.ServiceDesc{
	ServiceName: "zoikonex.catalogue.v1.OfferService",
	HandlerType: (*OfferServiceServer)(nil),
	Methods: []grpc.MethodDesc{
		{MethodName: "CreateOffer", Handler: _OfferService_CreateOffer_Handler},
		{MethodName: "GetOffer", Handler: _OfferService_GetOffer_Handler},
		{MethodName: "UpdateOffer", Handler: _OfferService_UpdateOffer_Handler},
	},
	Streams: []grpc.StreamDesc{},
}

func _OfferService_CreateOffer_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, _ grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(CreateOfferRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	return srv.(OfferServiceServer).CreateOffer(ctx, in)
}
func _OfferService_GetOffer_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, _ grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(GetOfferRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	return srv.(OfferServiceServer).GetOffer(ctx, in)
}
func _OfferService_UpdateOffer_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, _ grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(UpdateOfferRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	return srv.(OfferServiceServer).UpdateOffer(ctx, in)
}

// ─── PriceRule ────────────────────────────────────────────────────────────────

type CreatePriceRuleRequest struct {
	TenantId         string `protobuf:"bytes,1,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	BrandId          string `protobuf:"bytes,2,opt,name=brand_id,json=brandId,proto3" json:"brand_id,omitempty"`
	ProductId        string `protobuf:"bytes,3,opt,name=product_id,json=productId,proto3" json:"product_id,omitempty"`
	OfferId          string `protobuf:"bytes,4,opt,name=offer_id,json=offerId,proto3" json:"offer_id,omitempty"`
	CountryCode      string `protobuf:"bytes,5,opt,name=country_code,json=countryCode,proto3" json:"country_code,omitempty"`
	JurisdictionCode string `protobuf:"bytes,6,opt,name=jurisdiction_code,json=jurisdictionCode,proto3" json:"jurisdiction_code,omitempty"`
	// AmountMinorUnits is the price in smallest currency unit (cents, pence, etc.)
	AmountMinorUnits int64  `protobuf:"varint,7,opt,name=amount_minor_units,json=amountMinorUnits,proto3" json:"amount_minor_units,omitempty"`
	CurrencyCode     string `protobuf:"bytes,8,opt,name=currency_code,json=currencyCode,proto3" json:"currency_code,omitempty"`
	RoundingPolicyId string `protobuf:"bytes,9,opt,name=rounding_policy_id,json=roundingPolicyId,proto3" json:"rounding_policy_id,omitempty"`
	ChargeStructure  string `protobuf:"bytes,10,opt,name=charge_structure,json=chargeStructure,proto3" json:"charge_structure,omitempty"`
	BillingPeriod    string `protobuf:"bytes,11,opt,name=billing_period,json=billingPeriod,proto3" json:"billing_period,omitempty"`
	CatalogVersionId string `protobuf:"bytes,12,opt,name=catalog_version_id,json=catalogVersionId,proto3" json:"catalog_version_id,omitempty"`
}

type CreatePriceRuleResponse struct {
	PriceRuleId string                 `protobuf:"bytes,1,opt,name=price_rule_id,json=priceRuleId,proto3" json:"price_rule_id,omitempty"`
	CreatedAt   *timestamppb.Timestamp `protobuf:"bytes,2,opt,name=created_at,json=createdAt,proto3" json:"created_at,omitempty"`
}

type GetPriceRuleRequest struct {
	TenantId    string `protobuf:"bytes,1,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	PriceRuleId string `protobuf:"bytes,2,opt,name=price_rule_id,json=priceRuleId,proto3" json:"price_rule_id,omitempty"`
}

type GetPriceRuleResponse struct {
	PriceRuleId      string `protobuf:"bytes,1,opt,name=price_rule_id,json=priceRuleId,proto3" json:"price_rule_id,omitempty"`
	ProductId        string `protobuf:"bytes,2,opt,name=product_id,json=productId,proto3" json:"product_id,omitempty"`
	TenantId         string `protobuf:"bytes,3,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	AmountMinorUnits int64  `protobuf:"varint,4,opt,name=amount_minor_units,json=amountMinorUnits,proto3" json:"amount_minor_units,omitempty"`
	CurrencyCode     string `protobuf:"bytes,5,opt,name=currency_code,json=currencyCode,proto3" json:"currency_code,omitempty"`
	ChargeStructure  string `protobuf:"bytes,6,opt,name=charge_structure,json=chargeStructure,proto3" json:"charge_structure,omitempty"`
	BillingPeriod    string `protobuf:"bytes,7,opt,name=billing_period,json=billingPeriod,proto3" json:"billing_period,omitempty"`
}

type UpdatePriceRuleRequest struct {
	TenantId         string `protobuf:"bytes,1,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	PriceRuleId      string `protobuf:"bytes,2,opt,name=price_rule_id,json=priceRuleId,proto3" json:"price_rule_id,omitempty"`
	AmountMinorUnits int64  `protobuf:"varint,3,opt,name=amount_minor_units,json=amountMinorUnits,proto3" json:"amount_minor_units,omitempty"`
	CurrencyCode     string `protobuf:"bytes,4,opt,name=currency_code,json=currencyCode,proto3" json:"currency_code,omitempty"`
	RoundingPolicyId string `protobuf:"bytes,5,opt,name=rounding_policy_id,json=roundingPolicyId,proto3" json:"rounding_policy_id,omitempty"`
}

type UpdatePriceRuleResponse struct {
	PriceRuleId string                 `protobuf:"bytes,1,opt,name=price_rule_id,json=priceRuleId,proto3" json:"price_rule_id,omitempty"`
	UpdatedAt   *timestamppb.Timestamp `protobuf:"bytes,2,opt,name=updated_at,json=updatedAt,proto3" json:"updated_at,omitempty"`
}

type PriceRuleServiceServer interface {
	CreatePriceRule(context.Context, *CreatePriceRuleRequest) (*CreatePriceRuleResponse, error)
	GetPriceRule(context.Context, *GetPriceRuleRequest) (*GetPriceRuleResponse, error)
	UpdatePriceRule(context.Context, *UpdatePriceRuleRequest) (*UpdatePriceRuleResponse, error)
}

type UnimplementedPriceRuleServiceServer struct{}

func (*UnimplementedPriceRuleServiceServer) CreatePriceRule(context.Context, *CreatePriceRuleRequest) (*CreatePriceRuleResponse, error) {
	return nil, grpc.Errorf(grpc.Code(nil), "method CreatePriceRule not implemented")
}
func (*UnimplementedPriceRuleServiceServer) GetPriceRule(context.Context, *GetPriceRuleRequest) (*GetPriceRuleResponse, error) {
	return nil, grpc.Errorf(grpc.Code(nil), "method GetPriceRule not implemented")
}
func (*UnimplementedPriceRuleServiceServer) UpdatePriceRule(context.Context, *UpdatePriceRuleRequest) (*UpdatePriceRuleResponse, error) {
	return nil, grpc.Errorf(grpc.Code(nil), "method UpdatePriceRule not implemented")
}

func RegisterPriceRuleServiceServer(s *grpc.Server, srv PriceRuleServiceServer) {
	s.RegisterService(&_PriceRuleService_serviceDesc, srv)
}

var _PriceRuleService_serviceDesc = grpc.ServiceDesc{
	ServiceName: "zoikonex.catalogue.v1.PriceRuleService",
	HandlerType: (*PriceRuleServiceServer)(nil),
	Methods: []grpc.MethodDesc{
		{MethodName: "CreatePriceRule", Handler: _PriceRuleService_CreatePriceRule_Handler},
		{MethodName: "GetPriceRule", Handler: _PriceRuleService_GetPriceRule_Handler},
		{MethodName: "UpdatePriceRule", Handler: _PriceRuleService_UpdatePriceRule_Handler},
	},
	Streams: []grpc.StreamDesc{},
}

func _PriceRuleService_CreatePriceRule_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, _ grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(CreatePriceRuleRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	return srv.(PriceRuleServiceServer).CreatePriceRule(ctx, in)
}
func _PriceRuleService_GetPriceRule_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, _ grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(GetPriceRuleRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	return srv.(PriceRuleServiceServer).GetPriceRule(ctx, in)
}
func _PriceRuleService_UpdatePriceRule_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, _ grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(UpdatePriceRuleRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	return srv.(PriceRuleServiceServer).UpdatePriceRule(ctx, in)
}
