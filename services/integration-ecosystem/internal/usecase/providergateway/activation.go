package providergateway

import (
	"context"
	"crypto/subtle"
	"fmt"
	"log/slog"
	"strings"

	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	"zoikonex/integration-ecosystem/internal/domain/invocation"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	invocationUC "zoikonex/integration-ecosystem/internal/usecase/invocation"
)

// SIM activation: the one provisioning write the canonical gateway exposes.
//
// The write itself is sent at most once per Idempotency-Key (the invocation
// layer claims the key before anything leaves). Its answer is never taken as
// proof: a SIM is confirmed active only by ActivationStatus, on authoritative
// evidence — the provider's own notification for that request naming the same
// ICCID, or a subscriber read by that ICCID reporting it ACTIVE.

// WithActivationTracking enables ActivationStatus. reader reads what was
// recorded of a write by its key; hasher keys the ICCID so it can be compared
// with the one a provider notification named (stored only as an HMAC). Without
// a hasher a notification cannot be tied to a SIM and only a subscriber read
// can confirm.
func WithActivationTracking(reader invocation.OperationReader, hasher *guardrail.Hasher) Option {
	return func(u *usecase) {
		u.operations = reader
		u.hasher = hasher
	}
}

func (u *usecase) ActivateSIM(ctx context.Context, req *pc.SIMActivateRequest) (*Result, error) {
	if req == nil {
		return nil, pc.NewError(pc.ErrCodeInvalidRequest, "a SIM activation requires a request body", "", "")
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	result, err := u.dispatch(ctx, pc.OpSIMActivate, req, func(resp any) error {
		if _, ok := resp.(*pc.ProvisioningResult); !ok {
			return pc.NewError(pc.ErrCodeUnmapped,
				fmt.Sprintf("adapter returned %T for a SIM activation", resp), "", "")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if typed, ok := result.Response.(*pc.ProvisioningResult); ok {
		// The write's own answer is acceptance, never confirmation, however it
		// reads: a synchronous "ACTIVE" has been seen before the line worked.
		accepted := *typed
		accepted.Confirmed = false
		if accepted.State != pc.ServicePending {
			accepted.State = pc.ServicePending
		}
		result.Response = &accepted
	}
	return result, nil
}

// ActivationStatus reports what is known of one activation, and whether
// authoritative evidence confirms it.
func (u *usecase) ActivationStatus(ctx context.Context, req *pc.ActivationStatusRequest) (*pc.ActivationStatus, error) {
	if req == nil {
		return nil, pc.NewError(pc.ErrCodeInvalidRequest, "an activation status request requires a body", "", "")
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	if u.operations == nil {
		return nil, pc.NewError(pc.ErrCodeUnsupported, "activation tracking is not configured on this deployment", "", "")
	}
	// The same resolution the activation used: same tenant, brand and rules.
	conn, err := u.resolveConnector(ctx, pc.CapabilityProvisioning, pc.OpSIMActivate)
	if err != nil {
		return nil, err
	}
	op, err := u.operations.OperationByKey(ctx, conn.ConnectorID, req.IdempotencyKey)
	if err != nil {
		return nil, err
	}

	out := &pc.ActivationStatus{}
	if op == nil {
		out.Status = pc.ActivationNotSent
		out.Detail = "no request with this key reached the provider"
		return out, nil
	}
	out.InvocationID, out.ProviderTransactionID, out.UAT = op.InvocationID, op.ProviderTransactionID, op.IsUAT
	if op.ConnectorID != "" && !strings.EqualFold(op.ConnectorID, conn.ConnectorID) {
		// Sent through a connection that no longer resolves for this brand.
		// Its record cannot be read as this connection's, and it must never
		// read as unsent: only the subscriber's state can settle it.
		u.logger.WarnContext(ctx, "activation was sent through another connection of the tenant",
			slog.String("sent_connector_id", op.ConnectorID), slog.String("current_connector_id", conn.ConnectorID))
		return u.withLookupEvidence(ctx, req, out, pc.ActivationOutcomeUnknown,
			"the activation was sent through a connection that has since changed; its outcome is unknown")
	}
	out.ProviderResultCode = op.ProviderResultCode
	if op.CompletedResultCode != "" {
		out.ProviderResultCode = op.CompletedResultCode
	}

	if op.ClaimState != invocation.KeyCompleted {
		if u.now().Sub(op.ClaimedAt) <= invocationUC.StaleClaimAfter {
			out.Status = pc.ActivationInProgress
			out.Detail = "the activation request is still running"
			return out, nil
		}
		// Interrupted after claiming: it may have reached the provider. Only the
		// provider's state can say.
		return u.withLookupEvidence(ctx, req, out, pc.ActivationOutcomeUnknown,
			"the activation request was interrupted; its outcome is unknown")
	}

	// A refusal is definite: the provider answered that it did not apply it.
	if refused(op) {
		out.Status = pc.ActivationRejected
		out.Detail = "the provider refused the activation"
		return out, nil
	}

	if op.CompletionFinal && op.CompletedOutcome == invocation.OutcomeSuccess {
		if u.callbackNamesICCID(op, req.Subscriber.ICCID) {
			out.Status, out.ConfirmedBy = pc.ActivationConfirmed, pc.ConfirmedByCallback
			// The notification carries no number in clear; the read supplies it.
			u.readSubscriber(ctx, req, out)
			return out, nil
		}
		u.logger.WarnContext(ctx, "activation notification does not name the activated ICCID; not taken as confirmation",
			slog.String("invocation_id", op.InvocationID))
	}

	base, detail := pc.ActivationPending, "the provider accepted the activation and has not yet confirmed it"
	switch op.Outcome {
	case invocation.OutcomeSuccess, invocation.OutcomePending:
	default:
		// TIMEOUT, OUTCOME_UNKNOWN, PROVIDER_ERROR, TRANSPORT_ERROR after
		// dispatch: it may have been applied.
		base, detail = pc.ActivationOutcomeUnknown, "the activation reached the provider and its outcome is unknown"
	}
	return u.withLookupEvidence(ctx, req, out, base, detail)
}

// refused reports a definite refusal: a final notification saying so, or a
// refusal in the write's own answer that no notification has since overturned.
func refused(op *invocation.Operation) bool {
	if op.CompletionFinal {
		return op.CompletedOutcome == invocation.OutcomeProviderRejected
	}
	return op.Outcome == invocation.OutcomeProviderRejected || op.Outcome == invocation.OutcomeRejected
}

// activationNotificationTypes are the provider notification types that report
// the outcome of a SIM activation: MVNO-C's async spec name, and its slug.
var activationNotificationTypes = map[string]bool{"activatesubscriber": true, "activate_subscriber": true}

func (u *usecase) callbackNamesICCID(op *invocation.Operation, iccid string) bool {
	if u.hasher == nil || op.CallbackICCIDHMAC == "" {
		return false
	}
	// The notification must be an activation's: another request type that
	// happened to carry this transaction id is not evidence of activation.
	if !activationNotificationTypes[strings.ToLower(strings.TrimSpace(op.CallbackRequestType))] {
		return false
	}
	key, err := u.hasher.Key(guardrail.SubscriberRef{Type: guardrail.IdentifierICCID, Value: iccid})
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(key.HMAC), []byte(op.CallbackICCIDHMAC)) == 1
}

// withLookupEvidence reads the subscriber by ICCID. ACTIVE for the same ICCID
// confirms; anything else leaves base standing. A failed read is not evidence
// either way.
func (u *usecase) withLookupEvidence(ctx context.Context, req *pc.ActivationStatusRequest, out *pc.ActivationStatus,
	base pc.ActivationStatusCode, detail string) (*pc.ActivationStatus, error) {
	out.Status, out.Detail = base, detail
	if u.readSubscriber(ctx, req, out) {
		out.Status, out.ConfirmedBy, out.Detail = pc.ActivationConfirmed, pc.ConfirmedBySubscriberLookup, ""
	}
	return out, nil
}

// readSubscriber reads the subscriber by the activated ICCID and records its
// state and number on out. It reports whether the read showed that SIM ACTIVE.
func (u *usecase) readSubscriber(ctx context.Context, req *pc.ActivationStatusRequest, out *pc.ActivationStatus) bool {
	iccid := guardrail.Normalize(guardrail.IdentifierICCID, req.Subscriber.ICCID)
	res, err := u.GetSubscriber(ctx, &pc.SubscriberGetRequest{Subscriber: pc.SubscriberRef{ICCID: req.Subscriber.ICCID}})
	if err != nil {
		u.logger.InfoContext(ctx, "subscriber read for activation evidence failed",
			slog.String("error", invocationUC.MaskIdentifiers(err.Error())))
		return false
	}
	resp, ok := res.Response.(*pc.SubscriberGetResponse)
	if !ok || resp == nil {
		return false
	}
	out.SubscriberState = resp.State
	// A read that names a different SIM says nothing about this one.
	if got := guardrail.Normalize(guardrail.IdentifierICCID, resp.Subscriber.ICCID); got != "" && got != iccid {
		return false
	}
	if resp.State != pc.ServiceActive {
		return false
	}
	out.MSISDN = resp.Subscriber.MSISDN
	return true
}
