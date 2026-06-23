package dto

import "time"

// OCSReservationResponse is the high-density DTO for prepaid usage reservations.
// TARGET: ~300 bytes (down from 1.8KB in the internal model)
type OCSReservationResponse struct {
	ReservationID      string     `json:"reservation_id"`
	SubscriberID       string     `json:"subscriber_id"`
	Status             string     `json:"status"`
	Currency           string     `json:"currency"`
	ReservedUnits      int64      `json:"reserved_units"`
	DebitedUnits       *int64     `json:"debited_units,omitempty"`
	ExpiresAt          *time.Time `json:"expires_at,omitempty"`
	ReservedAt         *time.Time `json:"reserved_at,omitempty"`
	TraceRef           string     `json:"trace_ref,omitempty"`
}

// BalanceAccountResponse exposes only the customer-facing wallet metrics.
type BalanceAccountResponse struct {
	SubscriberID       string `json:"subscriber_id"`
	BalanceMinorUnits  int64  `json:"balance_minor_units"`
	ReservedMinorUnits int64  `json:"reserved_minor_units"`
	Currency           string `json:"currency"`
	Status             string `json:"status"`
	AccountType        string `json:"account_type,omitempty"`
}

// RatedChargeResponse is the lean record for postpaid usage history.
type RatedChargeResponse struct {
	RatedChargeID    string    `json:"rated_charge_id"`
	UsageType        string    `json:"usage_type"`
	Quantity         string    `json:"quantity"`
	Unit             string    `json:"unit"`
	AmountMinorUnits int64     `json:"amount_minor_units"`
	Currency         string    `json:"currency"`
	UsageOccurredAt  time.Time `json:"usage_occurred_at"`
	RatedAt          time.Time `json:"rated_at"`
}

// ErrorResponse follows the unified Domain 18/19 pattern.
type ErrorResponse struct {
	Code     string `json:"code"`
	Message  string `json:"message"`
	TraceRef string `json:"trace_ref,omitempty"`
}
