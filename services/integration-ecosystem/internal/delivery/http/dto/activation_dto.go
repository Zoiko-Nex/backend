package dto

// SIMActivationAccepted answers POST /v1/providers/provisioning/sims/activate.
// It is acceptance, never confirmation: confirmed is always false, and the
// outcome is read from POST /v1/providers/provisioning/sims/activation-status.
type SIMActivationAccepted struct {
	Response SIMActivationAcceptedResult `json:"response"`
	ProviderCallMeta
	// Replayed: an earlier request with this Idempotency-Key already reached
	// the provider and nothing was sent now.
	Replayed bool `json:"replayed,omitempty"`
}

type SIMActivationAcceptedResult struct {
	Subscriber        SubscriberRefResponse `json:"subscriber"`
	State             string                `json:"state"`
	Confirmed         bool                  `json:"confirmed"`
	ProviderReference string                `json:"provider_reference,omitempty"`
}

// SIMActivationStatusResponse answers the activation-status read.
//
// msisdn is the one full subscriber identifier a provisioning response carries,
// and only when status is CONFIRMED: it is the number being delivered to the
// caller that activated the SIM, which must record it. The ICCID is never
// echoed; the caller sent it.
type SIMActivationStatusResponse struct {
	Status                string `json:"status"`
	ConfirmedBy           string `json:"confirmed_by,omitempty"`
	MSISDN                string `json:"msisdn,omitempty"`
	SubscriberState       string `json:"subscriber_state,omitempty"`
	ProviderTransactionID string `json:"provider_transaction_id,omitempty"`
	ProviderResultCode    string `json:"provider_result_code,omitempty"`
	InvocationID          string `json:"invocation_id,omitempty"`
	UAT                   bool   `json:"uat,omitempty"`
	Detail                string `json:"detail,omitempty"`
}
