// Package pb holds the hand-authored gRPC contract types and service glue for
// the Payments domain, mirroring the simplified (non-protoc) style used across
// ZoikoNex services. Source of truth: proto/zoikonex/payments.proto.
package pb

import (
	"context"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// ─── Messages ─────────────────────────────────────────────────────────────────

type PaymentIntent struct {
	PaymentIntentId   string                 `protobuf:"bytes,1,opt,name=payment_intent_id,json=paymentIntentId,proto3" json:"payment_intent_id,omitempty"`
	TenantId          string                 `protobuf:"bytes,2,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	BrandId           string                 `protobuf:"bytes,3,opt,name=brand_id,json=brandId,proto3" json:"brand_id,omitempty"`
	InvoiceId         string                 `protobuf:"bytes,4,opt,name=invoice_id,json=invoiceId,proto3" json:"invoice_id,omitempty"`
	AccountId         string                 `protobuf:"bytes,5,opt,name=account_id,json=accountId,proto3" json:"account_id,omitempty"`
	CustomerId        string                 `protobuf:"bytes,6,opt,name=customer_id,json=customerId,proto3" json:"customer_id,omitempty"`
	PaymentRail       string                 `protobuf:"bytes,7,opt,name=payment_rail,json=paymentRail,proto3" json:"payment_rail,omitempty"`
	ProviderName      string                 `protobuf:"bytes,8,opt,name=provider_name,json=providerName,proto3" json:"provider_name,omitempty"`
	Status            string                 `protobuf:"bytes,9,opt,name=status,proto3" json:"status,omitempty"`
	AmountMinorUnits  int64                  `protobuf:"varint,10,opt,name=amount_minor_units,json=amountMinorUnits,proto3" json:"amount_minor_units,omitempty"`
	CurrencyCode      string                 `protobuf:"bytes,11,opt,name=currency_code,json=currencyCode,proto3" json:"currency_code,omitempty"`
	ProviderPaymentId string                 `protobuf:"bytes,12,opt,name=provider_payment_id,json=providerPaymentId,proto3" json:"provider_payment_id,omitempty"`
	EvidenceId        string                 `protobuf:"bytes,13,opt,name=evidence_id,json=evidenceId,proto3" json:"evidence_id,omitempty"`
	FailureReason     string                 `protobuf:"bytes,14,opt,name=failure_reason,json=failureReason,proto3" json:"failure_reason,omitempty"`
	Version           int32                  `protobuf:"varint,15,opt,name=version,proto3" json:"version,omitempty"`
	CreatedAt         *timestamppb.Timestamp `protobuf:"bytes,16,opt,name=created_at,json=createdAt,proto3" json:"created_at,omitempty"`
	UpdatedAt         *timestamppb.Timestamp `protobuf:"bytes,17,opt,name=updated_at,json=updatedAt,proto3" json:"updated_at,omitempty"`
}

type Refund struct {
	RefundId               string `protobuf:"bytes,1,opt,name=refund_id,json=refundId,proto3" json:"refund_id,omitempty"`
	PaymentIntentId        string `protobuf:"bytes,2,opt,name=payment_intent_id,json=paymentIntentId,proto3" json:"payment_intent_id,omitempty"`
	RefundAmountMinorUnits int64  `protobuf:"varint,3,opt,name=refund_amount_minor_units,json=refundAmountMinorUnits,proto3" json:"refund_amount_minor_units,omitempty"`
	CurrencyCode           string `protobuf:"bytes,4,opt,name=currency_code,json=currencyCode,proto3" json:"currency_code,omitempty"`
	ReasonCode             string `protobuf:"bytes,5,opt,name=reason_code,json=reasonCode,proto3" json:"reason_code,omitempty"`
	Status                 string `protobuf:"bytes,6,opt,name=status,proto3" json:"status,omitempty"`
	ProviderRefundId       string `protobuf:"bytes,7,opt,name=provider_refund_id,json=providerRefundId,proto3" json:"provider_refund_id,omitempty"`
}

type Settlement struct {
	SettlementId          string                 `protobuf:"bytes,1,opt,name=settlement_id,json=settlementId,proto3" json:"settlement_id,omitempty"`
	PaymentIntentId       string                 `protobuf:"bytes,2,opt,name=payment_intent_id,json=paymentIntentId,proto3" json:"payment_intent_id,omitempty"`
	ProviderName          string                 `protobuf:"bytes,3,opt,name=provider_name,json=providerName,proto3" json:"provider_name,omitempty"`
	GrossAmountMinorUnits int64                  `protobuf:"varint,4,opt,name=gross_amount_minor_units,json=grossAmountMinorUnits,proto3" json:"gross_amount_minor_units,omitempty"`
	FeeAmountMinorUnits   int64                  `protobuf:"varint,5,opt,name=fee_amount_minor_units,json=feeAmountMinorUnits,proto3" json:"fee_amount_minor_units,omitempty"`
	NetAmountMinorUnits   int64                  `protobuf:"varint,6,opt,name=net_amount_minor_units,json=netAmountMinorUnits,proto3" json:"net_amount_minor_units,omitempty"`
	CurrencyCode          string                 `protobuf:"bytes,7,opt,name=currency_code,json=currencyCode,proto3" json:"currency_code,omitempty"`
	SettledAt             *timestamppb.Timestamp `protobuf:"bytes,8,opt,name=settled_at,json=settledAt,proto3" json:"settled_at,omitempty"`
}

type CreatePaymentIntentRequest struct {
	InvoiceId          string `protobuf:"bytes,1,opt,name=invoice_id,json=invoiceId,proto3" json:"invoice_id,omitempty"`
	AccountId          string `protobuf:"bytes,2,opt,name=account_id,json=accountId,proto3" json:"account_id,omitempty"`
	CustomerId         string `protobuf:"bytes,3,opt,name=customer_id,json=customerId,proto3" json:"customer_id,omitempty"`
	PaymentRail        string `protobuf:"bytes,4,opt,name=payment_rail,json=paymentRail,proto3" json:"payment_rail,omitempty"`
	ProviderName       string `protobuf:"bytes,5,opt,name=provider_name,json=providerName,proto3" json:"provider_name,omitempty"`
	AmountMinorUnits   int64  `protobuf:"varint,6,opt,name=amount_minor_units,json=amountMinorUnits,proto3" json:"amount_minor_units,omitempty"`
	CurrencyCode       string `protobuf:"bytes,7,opt,name=currency_code,json=currencyCode,proto3" json:"currency_code,omitempty"`
	PaymentMethodToken string `protobuf:"bytes,8,opt,name=payment_method_token,json=paymentMethodToken,proto3" json:"payment_method_token,omitempty"`
	JurisdictionCode   string `protobuf:"bytes,9,opt,name=jurisdiction_code,json=jurisdictionCode,proto3" json:"jurisdiction_code,omitempty"`
	IdempotencyKey     string `protobuf:"bytes,10,opt,name=idempotency_key,json=idempotencyKey,proto3" json:"idempotency_key,omitempty"`
}

type GetPaymentIntentRequest struct {
	PaymentIntentId string `protobuf:"bytes,1,opt,name=payment_intent_id,json=paymentIntentId,proto3" json:"payment_intent_id,omitempty"`
}

type AuthorisePaymentRequest struct {
	PaymentIntentId string `protobuf:"bytes,1,opt,name=payment_intent_id,json=paymentIntentId,proto3" json:"payment_intent_id,omitempty"`
}

type CapturePaymentRequest struct {
	PaymentIntentId string `protobuf:"bytes,1,opt,name=payment_intent_id,json=paymentIntentId,proto3" json:"payment_intent_id,omitempty"`
}

type VoidPaymentRequest struct {
	PaymentIntentId string `protobuf:"bytes,1,opt,name=payment_intent_id,json=paymentIntentId,proto3" json:"payment_intent_id,omitempty"`
	Reason          string `protobuf:"bytes,2,opt,name=reason,proto3" json:"reason,omitempty"`
}

type RefundPaymentRequest struct {
	PaymentIntentId        string `protobuf:"bytes,1,opt,name=payment_intent_id,json=paymentIntentId,proto3" json:"payment_intent_id,omitempty"`
	RefundAmountMinorUnits int64  `protobuf:"varint,2,opt,name=refund_amount_minor_units,json=refundAmountMinorUnits,proto3" json:"refund_amount_minor_units,omitempty"`
	CurrencyCode           string `protobuf:"bytes,3,opt,name=currency_code,json=currencyCode,proto3" json:"currency_code,omitempty"`
	ReasonCode             string `protobuf:"bytes,4,opt,name=reason_code,json=reasonCode,proto3" json:"reason_code,omitempty"`
	ReasonDescription      string `protobuf:"bytes,5,opt,name=reason_description,json=reasonDescription,proto3" json:"reason_description,omitempty"`
	IdempotencyKey         string `protobuf:"bytes,6,opt,name=idempotency_key,json=idempotencyKey,proto3" json:"idempotency_key,omitempty"`
}

type RecordSettlementRequest struct {
	PaymentIntentId       string                 `protobuf:"bytes,1,opt,name=payment_intent_id,json=paymentIntentId,proto3" json:"payment_intent_id,omitempty"`
	ProviderName          string                 `protobuf:"bytes,2,opt,name=provider_name,json=providerName,proto3" json:"provider_name,omitempty"`
	SettlementBatchId     string                 `protobuf:"bytes,3,opt,name=settlement_batch_id,json=settlementBatchId,proto3" json:"settlement_batch_id,omitempty"`
	SettlementFileRef     string                 `protobuf:"bytes,4,opt,name=settlement_file_ref,json=settlementFileRef,proto3" json:"settlement_file_ref,omitempty"`
	GrossAmountMinorUnits int64                  `protobuf:"varint,5,opt,name=gross_amount_minor_units,json=grossAmountMinorUnits,proto3" json:"gross_amount_minor_units,omitempty"`
	FeeAmountMinorUnits   int64                  `protobuf:"varint,6,opt,name=fee_amount_minor_units,json=feeAmountMinorUnits,proto3" json:"fee_amount_minor_units,omitempty"`
	CurrencyCode          string                 `protobuf:"bytes,7,opt,name=currency_code,json=currencyCode,proto3" json:"currency_code,omitempty"`
	FxRateId              string                 `protobuf:"bytes,8,opt,name=fx_rate_id,json=fxRateId,proto3" json:"fx_rate_id,omitempty"`
	FxRateSource          string                 `protobuf:"bytes,9,opt,name=fx_rate_source,json=fxRateSource,proto3" json:"fx_rate_source,omitempty"`
	FxRateValue           string                 `protobuf:"bytes,10,opt,name=fx_rate_value,json=fxRateValue,proto3" json:"fx_rate_value,omitempty"`
	FxRateTimestamp       *timestamppb.Timestamp `protobuf:"bytes,11,opt,name=fx_rate_timestamp,json=fxRateTimestamp,proto3" json:"fx_rate_timestamp,omitempty"`
}

// ─── Service contract ───────────────────────────────────────────────────────

// PaymentsServiceServer is the server API for PaymentsService.
type PaymentsServiceServer interface {
	CreatePaymentIntent(context.Context, *CreatePaymentIntentRequest) (*PaymentIntent, error)
	GetPaymentIntent(context.Context, *GetPaymentIntentRequest) (*PaymentIntent, error)
	AuthorisePayment(context.Context, *AuthorisePaymentRequest) (*PaymentIntent, error)
	CapturePayment(context.Context, *CapturePaymentRequest) (*PaymentIntent, error)
	VoidPayment(context.Context, *VoidPaymentRequest) (*PaymentIntent, error)
	RefundPayment(context.Context, *RefundPaymentRequest) (*Refund, error)
	RecordSettlement(context.Context, *RecordSettlementRequest) (*Settlement, error)
}

// UnimplementedPaymentsServiceServer can be embedded for forward compatibility.
type UnimplementedPaymentsServiceServer struct{}

func (*UnimplementedPaymentsServiceServer) CreatePaymentIntent(context.Context, *CreatePaymentIntentRequest) (*PaymentIntent, error) {
	return nil, status.Errorf(codes.Unimplemented, "method CreatePaymentIntent not implemented")
}
func (*UnimplementedPaymentsServiceServer) GetPaymentIntent(context.Context, *GetPaymentIntentRequest) (*PaymentIntent, error) {
	return nil, status.Errorf(codes.Unimplemented, "method GetPaymentIntent not implemented")
}
func (*UnimplementedPaymentsServiceServer) AuthorisePayment(context.Context, *AuthorisePaymentRequest) (*PaymentIntent, error) {
	return nil, status.Errorf(codes.Unimplemented, "method AuthorisePayment not implemented")
}
func (*UnimplementedPaymentsServiceServer) CapturePayment(context.Context, *CapturePaymentRequest) (*PaymentIntent, error) {
	return nil, status.Errorf(codes.Unimplemented, "method CapturePayment not implemented")
}
func (*UnimplementedPaymentsServiceServer) VoidPayment(context.Context, *VoidPaymentRequest) (*PaymentIntent, error) {
	return nil, status.Errorf(codes.Unimplemented, "method VoidPayment not implemented")
}
func (*UnimplementedPaymentsServiceServer) RefundPayment(context.Context, *RefundPaymentRequest) (*Refund, error) {
	return nil, status.Errorf(codes.Unimplemented, "method RefundPayment not implemented")
}
func (*UnimplementedPaymentsServiceServer) RecordSettlement(context.Context, *RecordSettlementRequest) (*Settlement, error) {
	return nil, status.Errorf(codes.Unimplemented, "method RecordSettlement not implemented")
}

func RegisterPaymentsServiceServer(s *grpc.Server, srv PaymentsServiceServer) {
	s.RegisterService(&_PaymentsService_serviceDesc, srv)
}

var _PaymentsService_serviceDesc = grpc.ServiceDesc{
	ServiceName: "zoikonex.payments.v1.PaymentsService",
	HandlerType: (*PaymentsServiceServer)(nil),
	Methods: []grpc.MethodDesc{
		{MethodName: "CreatePaymentIntent", Handler: _PaymentsService_CreatePaymentIntent_Handler},
		{MethodName: "GetPaymentIntent", Handler: _PaymentsService_GetPaymentIntent_Handler},
		{MethodName: "AuthorisePayment", Handler: _PaymentsService_AuthorisePayment_Handler},
		{MethodName: "CapturePayment", Handler: _PaymentsService_CapturePayment_Handler},
		{MethodName: "VoidPayment", Handler: _PaymentsService_VoidPayment_Handler},
		{MethodName: "RefundPayment", Handler: _PaymentsService_RefundPayment_Handler},
		{MethodName: "RecordSettlement", Handler: _PaymentsService_RecordSettlement_Handler},
	},
	Streams:  []grpc.StreamDesc{},
	Metadata: "proto/zoikonex/payments.proto",
}

func _PaymentsService_CreatePaymentIntent_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(CreatePaymentIntentRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(PaymentsServiceServer).CreatePaymentIntent(ctx, in)
	}
	info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/zoikonex.payments.v1.PaymentsService/CreatePaymentIntent"}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(PaymentsServiceServer).CreatePaymentIntent(ctx, req.(*CreatePaymentIntentRequest))
	}
	return interceptor(ctx, in, info, handler)
}

func _PaymentsService_GetPaymentIntent_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(GetPaymentIntentRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(PaymentsServiceServer).GetPaymentIntent(ctx, in)
	}
	info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/zoikonex.payments.v1.PaymentsService/GetPaymentIntent"}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(PaymentsServiceServer).GetPaymentIntent(ctx, req.(*GetPaymentIntentRequest))
	}
	return interceptor(ctx, in, info, handler)
}

func _PaymentsService_AuthorisePayment_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(AuthorisePaymentRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(PaymentsServiceServer).AuthorisePayment(ctx, in)
	}
	info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/zoikonex.payments.v1.PaymentsService/AuthorisePayment"}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(PaymentsServiceServer).AuthorisePayment(ctx, req.(*AuthorisePaymentRequest))
	}
	return interceptor(ctx, in, info, handler)
}

func _PaymentsService_CapturePayment_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(CapturePaymentRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(PaymentsServiceServer).CapturePayment(ctx, in)
	}
	info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/zoikonex.payments.v1.PaymentsService/CapturePayment"}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(PaymentsServiceServer).CapturePayment(ctx, req.(*CapturePaymentRequest))
	}
	return interceptor(ctx, in, info, handler)
}

func _PaymentsService_VoidPayment_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(VoidPaymentRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(PaymentsServiceServer).VoidPayment(ctx, in)
	}
	info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/zoikonex.payments.v1.PaymentsService/VoidPayment"}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(PaymentsServiceServer).VoidPayment(ctx, req.(*VoidPaymentRequest))
	}
	return interceptor(ctx, in, info, handler)
}

func _PaymentsService_RefundPayment_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(RefundPaymentRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(PaymentsServiceServer).RefundPayment(ctx, in)
	}
	info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/zoikonex.payments.v1.PaymentsService/RefundPayment"}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(PaymentsServiceServer).RefundPayment(ctx, req.(*RefundPaymentRequest))
	}
	return interceptor(ctx, in, info, handler)
}

func _PaymentsService_RecordSettlement_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(RecordSettlementRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(PaymentsServiceServer).RecordSettlement(ctx, in)
	}
	info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/zoikonex.payments.v1.PaymentsService/RecordSettlement"}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(PaymentsServiceServer).RecordSettlement(ctx, req.(*RecordSettlementRequest))
	}
	return interceptor(ctx, in, info, handler)
}
