package mapper

import (
	"github.com/zoiko/zoikonex/services/rating-charging/internal/delivery/http/dto"
	"github.com/zoiko/zoikonex/services/rating-charging/internal/domain/rating"
)

// ToOCSReservationResponse surgical mapping with no reflection.
func ToOCSReservationResponse(m *rating.OCSReservation, traceID string) dto.OCSReservationResponse {
	return dto.OCSReservationResponse{
		ReservationID: m.ReservationID,
		SubscriberID:  m.SubscriberID,
		Status:        m.Status,
		Currency:      m.CurrencyCode,
		ReservedUnits: m.ReservedMinorUnits,
		DebitedUnits:  m.DebitedMinorUnits,
		ExpiresAt:     m.ExpiresAt,
		ReservedAt:    m.ReservedAt,
		TraceRef:      traceID,
	}
}

// ToBalanceAccountResponse maps the wallet state for the consumer.
func ToBalanceAccountResponse(m *rating.BalanceAccount) dto.BalanceAccountResponse {
	return dto.BalanceAccountResponse{
		SubscriberID:       m.SubscriberID,
		BalanceMinorUnits:  m.BalanceMinorUnits,
		ReservedMinorUnits: m.ReservedMinorUnits,
		Currency:           m.CurrencyCode,
		Status:             m.Status,
		AccountType:        "PREPAID",
	}
}

// ToRatedChargeResponse maps a single rated event with lean metadata.
func ToRatedChargeResponse(m *rating.RatedCharge) dto.RatedChargeResponse {
	return dto.RatedChargeResponse{
		RatedChargeID:    m.RatedChargeID,
		UsageType:        m.UsageType,
		Quantity:         m.Quantity,
		Unit:             m.QuantityUnit,
		AmountMinorUnits: m.AmountMinorUnits,
		Currency:         m.CurrencyCode,
		UsageOccurredAt:  m.UsageOccurredAt,
		RatedAt:          m.RatedAt,
	}
}
