package mapper

import (
	"zoikonex/payments/internal/delivery/http/dto"
	"zoikonex/payments/internal/domain/payment"
	paymentUC "zoikonex/payments/internal/usecase/payment"
)

// PrivacyPolicy defines which sensitive fields are permitted in the target jurisdiction.
type PrivacyPolicy struct {
	AllowPaymentToken      bool
	AllowProviderReference bool
}

// MapToPaymentResponse transforms a domain PaymentIntent into a hardened DTO.
// It enforces ZN-ADR-018 redlining and handles jurisdiction-conditional visibility.
func MapToPaymentResponse(pi *payment.PaymentIntent, policy PrivacyPolicy) dto.PaymentIntentResponse {
	res := dto.PaymentIntentResponse{
		ID:           pi.ID,
		Status:       pi.Status,
		Simulated:    pi.Simulated,
		PaymentRail:  pi.PaymentRail,
		ProviderName: pi.ProviderName,

		AmountMinorUnits: pi.AmountMinorUnits,
		CurrencyCode:     pi.CurrencyCode,

		InvoiceID:  pi.InvoiceID,
		AccountID:  pi.AccountID,
		CustomerID: pi.CustomerID,

		AuthorisedAt: pi.AuthorisedAt,
		CapturedAt:   pi.CapturedAt,
		SettledAt:    pi.SettledAt,
		FailedAt:     pi.FailedAt,

		Version:   pi.Version,
		CreatedAt: pi.CreatedAt,
		UpdatedAt: pi.UpdatedAt,
	}

	// Pointer-hardened optional fields
	if pi.SettledAmountMinorUnits > 0 {
		val := pi.SettledAmountMinorUnits
		res.SettledAmountMinorUnits = &val
	}
	if pi.SettledCurrencyCode != "" {
		val := pi.SettledCurrencyCode
		res.SettledCurrencyCode = &val
	}
	if pi.FailureReason != "" {
		val := pi.FailureReason
		res.FailureReason = &val
	}

	// Nested FX Snapshot
	if pi.FX != nil {
		res.FX = &dto.FXDTO{
			RateID:         pi.FX.RateID,
			RateSource:     pi.FX.RateSource,
			BaseCurrency:   pi.FX.BaseCurrency,
			TargetCurrency: pi.FX.TargetCurrency,
			RateValue:      pi.FX.RateValue,
		}
		if !pi.FX.RateTimestamp.IsZero() {
			ts := pi.FX.RateTimestamp
			res.FX.RateTimestamp = &ts
		}
	}

	// Conditional-by-Jurisdiction Enforcement
	if policy.AllowPaymentToken && pi.PaymentMethodToken != "" {
		val := pi.PaymentMethodToken
		res.PaymentMethodToken = &val
	}
	if policy.AllowProviderReference && pi.ProviderPaymentID != "" {
		val := pi.ProviderPaymentID
		res.ProviderPaymentID = &val
	}

	return res
}

// MapToPaymentListResponse handles high-density slice pre-allocation.
func MapToPaymentListResponse(items []payment.PaymentIntent, policy PrivacyPolicy) []dto.PaymentIntentResponse {
	if items == nil {
		return nil
	}

	// Pre-allocate to prevent slice doubling / GC pressure (ZN-ADR-018 Rule 3)
	res := make([]dto.PaymentIntentResponse, len(items))
	for i := range items {
		res[i] = MapToPaymentResponse(&items[i], policy)
	}
	return res
}

// MapToDashboardResponse maps technical metrics from the usecase Dashboard.
func MapToDashboardResponse(dash *paymentUC.Dashboard) dto.PaymentDashboardResponse {
	if dash == nil || dash.IntentsByStatus == nil {
		return dto.PaymentDashboardResponse{}
	}

	created := int64(dash.IntentsByStatus[payment.StatusCreated])
	captured := int64(dash.IntentsByStatus[payment.StatusCaptured])
	failed := int64(dash.IntentsByStatus[payment.StatusFailed])

	total := created + captured + failed
	rate := 0
	if total > 0 {
		rate = int((captured * 100) / total)
	}

	return dto.PaymentDashboardResponse{
		TotalCreated:   created,
		TotalCaptured:  captured,
		TotalFailed:    failed,
		ProcessingRate: rate,
		TotalSimulated: int64(dash.SimulatedIntents),
	}
}
