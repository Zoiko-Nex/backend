package grpc

import (
	"context"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"zoikonex/payments/internal/delivery/grpc/pb"
	paymentDomain "zoikonex/payments/internal/domain/payment"
	refundDomain "zoikonex/payments/internal/domain/refund"
	settlementDomain "zoikonex/payments/internal/domain/settlement"
	paymentUC "zoikonex/payments/internal/usecase/payment"
	refundUC "zoikonex/payments/internal/usecase/refund"
	settlementUC "zoikonex/payments/internal/usecase/settlement"
)

// paymentServer is the internal (service-to-service) gRPC surface for Payments.
// Tenant/brand/correlation come from request metadata (bound by TenantInterceptor),
// never from the message body — matching the platform tenant-isolation rule.
type paymentServer struct {
	pb.UnimplementedPaymentsServiceServer
	payments    paymentUC.PaymentUsecase
	refunds     refundUC.RefundUsecase
	settlements settlementUC.SettlementUsecase
}

func NewPaymentServer(payments paymentUC.PaymentUsecase, refunds refundUC.RefundUsecase, settlements settlementUC.SettlementUsecase) pb.PaymentsServiceServer {
	return &paymentServer{payments: payments, refunds: refunds, settlements: settlements}
}

func (s *paymentServer) CreatePaymentIntent(ctx context.Context, req *pb.CreatePaymentIntentRequest) (*pb.PaymentIntent, error) {
	tenantID := TenantIDFromCtx(ctx)
	brandID := BrandIDFromCtx(ctx)
	pi, err := s.payments.CreateIntent(ctx, tenantID, brandID, paymentUC.CreateInput{
		InvoiceID:          req.InvoiceId,
		AccountID:          req.AccountId,
		CustomerID:         req.CustomerId,
		PaymentRail:        req.PaymentRail,
		ProviderName:       req.ProviderName,
		AmountMinorUnits:   req.AmountMinorUnits,
		CurrencyCode:       req.CurrencyCode,
		PaymentMethodToken: req.PaymentMethodToken,
		JurisdictionCode:   req.JurisdictionCode,
		IdempotencyKey:     req.IdempotencyKey,
		CorrelationID:      CorrelationIDFromCtx(ctx),
	})
	if err != nil {
		return nil, err
	}
	return toPBIntent(pi), nil
}

func (s *paymentServer) GetPaymentIntent(ctx context.Context, req *pb.GetPaymentIntentRequest) (*pb.PaymentIntent, error) {
	pi, err := s.payments.GetIntent(ctx, TenantIDFromCtx(ctx), req.PaymentIntentId)
	if err != nil {
		return nil, err
	}
	return toPBIntent(pi), nil
}

func (s *paymentServer) AuthorisePayment(ctx context.Context, req *pb.AuthorisePaymentRequest) (*pb.PaymentIntent, error) {
	pi, err := s.payments.Authorise(ctx, TenantIDFromCtx(ctx), req.PaymentIntentId)
	if err != nil {
		return nil, err
	}
	return toPBIntent(pi), nil
}

func (s *paymentServer) CapturePayment(ctx context.Context, req *pb.CapturePaymentRequest) (*pb.PaymentIntent, error) {
	pi, err := s.payments.Capture(ctx, TenantIDFromCtx(ctx), req.PaymentIntentId)
	if err != nil {
		return nil, err
	}
	return toPBIntent(pi), nil
}

func (s *paymentServer) VoidPayment(ctx context.Context, req *pb.VoidPaymentRequest) (*pb.PaymentIntent, error) {
	pi, err := s.payments.Void(ctx, TenantIDFromCtx(ctx), req.PaymentIntentId, req.Reason)
	if err != nil {
		return nil, err
	}
	return toPBIntent(pi), nil
}

func (s *paymentServer) RefundPayment(ctx context.Context, req *pb.RefundPaymentRequest) (*pb.Refund, error) {
	rf, err := s.refunds.CreateRefund(ctx, TenantIDFromCtx(ctx), refundUC.CreateInput{
		PaymentIntentID:   req.PaymentIntentId,
		RefundAmountMinor: req.RefundAmountMinorUnits,
		CurrencyCode:      req.CurrencyCode,
		ReasonCode:        req.ReasonCode,
		ReasonDescription: req.ReasonDescription,
		IdempotencyKey:    req.IdempotencyKey,
		CorrelationID:     CorrelationIDFromCtx(ctx),
	})
	if err != nil {
		return nil, err
	}
	return toPBRefund(rf), nil
}

func (s *paymentServer) RecordSettlement(ctx context.Context, req *pb.RecordSettlementRequest) (*pb.Settlement, error) {
	var fxTS *time.Time
	if req.FxRateTimestamp != nil {
		t := req.FxRateTimestamp.AsTime()
		fxTS = &t
	}
	st, err := s.settlements.RecordSettlement(ctx, TenantIDFromCtx(ctx), settlementUC.RecordInput{
		PaymentIntentID:   req.PaymentIntentId,
		ProviderName:      req.ProviderName,
		SettlementBatchID: req.SettlementBatchId,
		SettlementFileRef: req.SettlementFileRef,
		GrossAmountMinor:  req.GrossAmountMinorUnits,
		FeeAmountMinor:    req.FeeAmountMinorUnits,
		CurrencyCode:      req.CurrencyCode,
		CorrelationID:     CorrelationIDFromCtx(ctx),
		FXRateID:          req.FxRateId,
		FXRateSource:      req.FxRateSource,
		FXRateValue:       req.FxRateValue,
		FXRateTimestamp:   fxTS,
	})
	if err != nil {
		return nil, err
	}
	return toPBSettlement(st), nil
}

// ─── domain → pb mappers ──────────────────────────────────────────────────────

func toPBIntent(pi *paymentDomain.PaymentIntent) *pb.PaymentIntent {
	if pi == nil {
		return nil
	}
	out := &pb.PaymentIntent{
		PaymentIntentId:   pi.ID,
		TenantId:          pi.TenantID,
		BrandId:           pi.BrandID,
		InvoiceId:         pi.InvoiceID,
		AccountId:         pi.AccountID,
		CustomerId:        pi.CustomerID,
		PaymentRail:       pi.PaymentRail,
		ProviderName:      pi.ProviderName,
		Status:            pi.Status,
		AmountMinorUnits:  pi.AmountMinorUnits,
		CurrencyCode:      pi.CurrencyCode,
		ProviderPaymentId: pi.ProviderPaymentID,
		EvidenceId:        pi.EvidenceID,
		FailureReason:     pi.FailureReason,
		Version:           int32(pi.Version),
	}
	if !pi.CreatedAt.IsZero() {
		out.CreatedAt = timestamppb.New(pi.CreatedAt)
	}
	if !pi.UpdatedAt.IsZero() {
		out.UpdatedAt = timestamppb.New(pi.UpdatedAt)
	}
	return out
}

func toPBRefund(rf *refundDomain.Refund) *pb.Refund {
	if rf == nil {
		return nil
	}
	return &pb.Refund{
		RefundId:               rf.ID,
		PaymentIntentId:        rf.PaymentIntentID,
		RefundAmountMinorUnits: rf.RefundAmountMinor,
		CurrencyCode:           rf.CurrencyCode,
		ReasonCode:             rf.ReasonCode,
		Status:                 rf.Status,
		ProviderRefundId:       rf.ProviderRefundID,
	}
}

func toPBSettlement(st *settlementDomain.Settlement) *pb.Settlement {
	if st == nil {
		return nil
	}
	out := &pb.Settlement{
		SettlementId:          st.ID,
		PaymentIntentId:       st.PaymentIntentID,
		ProviderName:          st.ProviderName,
		GrossAmountMinorUnits: st.GrossAmountMinor,
		FeeAmountMinorUnits:   st.FeeAmountMinor,
		NetAmountMinorUnits:   st.NetAmountMinor,
		CurrencyCode:          st.CurrencyCode,
	}
	if !st.SettledAt.IsZero() {
		out.SettledAt = timestamppb.New(st.SettledAt)
	}
	return out
}
