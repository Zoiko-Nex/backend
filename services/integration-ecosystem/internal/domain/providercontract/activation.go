package providercontract

import "strings"

// SIM activation status: what is known of one provisioning.sim.activate write,
// asked by the Idempotency-Key it was sent with. It is how a caller learns the
// outcome of an activation without sending it again (INT-API-016): an
// activation is never confirmed by the write's own answer, however it reads.

// ActivationStatusCode is the normalised state of one activation.
type ActivationStatusCode string

const (
	// ActivationNotSent: nothing reached the provider under this key — it was
	// never sent, or it was refused before dispatch. Sending it is safe.
	ActivationNotSent ActivationStatusCode = "NOT_SENT"
	// ActivationInProgress: a request with this key is still running.
	ActivationInProgress ActivationStatusCode = "IN_PROGRESS"
	// ActivationPending: the provider accepted the request and has not yet given
	// authoritative evidence that the line is active.
	ActivationPending ActivationStatusCode = "PENDING"
	// ActivationOutcomeUnknown: the request may have reached the provider and
	// nothing says what happened. It must not be sent again; it is resolved by
	// reading the provider's state, or by an operator.
	ActivationOutcomeUnknown ActivationStatusCode = "OUTCOME_UNKNOWN"
	// ActivationRejected: the provider refused it. Its effect was not applied.
	ActivationRejected ActivationStatusCode = "REJECTED"
	// ActivationConfirmed: authoritative evidence says the SIM is active.
	ActivationConfirmed ActivationStatusCode = "CONFIRMED"
)

// What confirmed an activation.
const (
	// ConfirmedByCallback: the provider's own notification for this request
	// (matched by transaction id) reported success and named this ICCID.
	ConfirmedByCallback = "PROVIDER_CALLBACK"
	// ConfirmedBySubscriberLookup: a read of the subscriber by this ICCID
	// reported it ACTIVE.
	ConfirmedBySubscriberLookup = "SUBSCRIBER_LOOKUP"
)

// ActivationStatusRequest asks for the status of one activation. The ICCID is
// the one the activation named: evidence counts only when it names the same SIM.
type ActivationStatusRequest struct {
	IdempotencyKey string        `json:"idempotency_key"`
	Subscriber     SubscriberRef `json:"subscriber"`
}

func (r *ActivationStatusRequest) Validate() error {
	if strings.TrimSpace(r.IdempotencyKey) == "" {
		return NewError(ErrCodeInvalidRequest, "idempotency_key is required: it names the activation being asked about", "", "")
	}
	if strings.TrimSpace(r.Subscriber.ICCID) == "" {
		return NewError(ErrCodeInvalidRequest, "subscriber.iccid is required: evidence must name the SIM that was activated", "", "")
	}
	return nil
}

// ActivationStatus is the answer.
type ActivationStatus struct {
	Status ActivationStatusCode `json:"status"`
	// ConfirmedBy is set when Status is CONFIRMED.
	ConfirmedBy string `json:"confirmed_by,omitempty"`
	// MSISDN is the number now on the SIM, read from the provider. Only when
	// CONFIRMED, and only when the provider's subscriber read supplied it.
	MSISDN string `json:"msisdn,omitempty"`
	// SubscriberState is the state the subscriber read reported, when one ran.
	SubscriberState ServiceState `json:"subscriber_state,omitempty"`
	// ProviderTransactionID is the transaction id the request carried (the
	// provider reference for support and reconciliation).
	ProviderTransactionID string `json:"provider_transaction_id,omitempty"`
	ProviderResultCode    string `json:"provider_result_code,omitempty"`
	InvocationID          string `json:"invocation_id,omitempty"`
	UAT                   bool   `json:"uat,omitempty"`
	// Detail explains a status that is not CONFIRMED, for an operator.
	Detail string `json:"detail,omitempty"`
}
