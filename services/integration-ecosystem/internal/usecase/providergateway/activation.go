package providergateway

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	"zoikonex/integration-ecosystem/internal/domain/invocation"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	invocationUC "zoikonex/integration-ecosystem/internal/usecase/invocation"
)

// SIM activation, and the status read it shares with line changes
// (linechange.go).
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
	return u.sendProvisioningWrite(ctx, pc.OpSIMActivate, req)
}

// sendProvisioningWrite sends a write whose answer is only ever acceptance: a
// synchronous "ACTIVE" has been seen before the line worked.
func (u *usecase) sendProvisioningWrite(ctx context.Context, op pc.Operation, req any) (*Result, error) {
	result, err := u.dispatch(ctx, op, req, func(resp any) error {
		if _, ok := resp.(*pc.ProvisioningResult); !ok {
			return pc.NewError(pc.ErrCodeUnmapped, fmt.Sprintf("adapter returned %T for %s", resp, op), "", "")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	accepted := *result.Response.(*pc.ProvisioningResult)
	accepted.Confirmed, accepted.State = false, pc.ServicePending
	result.Response = &accepted
	return result, nil
}

// ValidateSIMActivationMapping resolves an activation's canonical references
// through exactly the connector and adapter an activation would use, and
// compares the provider values with the caller's expected codes (issue #230).
// Read-only: nothing is built, no Idempotency-Key is claimed, no invocation is
// recorded and the provider is not called. The answer never carries a
// provider value. A reference with no registered mapping is UNMAPPED.
func (u *usecase) ValidateSIMActivationMapping(ctx context.Context, req *pc.SIMActivationMappingCheck) (*pc.SIMActivationMappingResult, error) {
	if req == nil {
		return nil, pc.NewError(pc.ErrCodeInvalidRequest, "an activation mapping check requires a request body", "", "")
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	_, conn, adapter, err := u.bindAdapter(ctx, pc.OpSIMActivate)
	if err != nil {
		return nil, err
	}
	resolver, ok := adapter.(pc.SIMActivationResolver)
	if !ok {
		return nil, pc.NewError(pc.ErrCodeUnsupported,
			fmt.Sprintf("provider %q cannot verify expected provider codes", conn.ProviderName), "", "")
	}
	out := &pc.SIMActivationMappingResult{
		Provider: conn.ProviderName, ContractVersion: pc.ContractVersion, MismatchedFields: []string{},
	}
	res, err := resolver.ResolveSIMActivation(ctx, req.PlanReference, req.BillingReference)
	if err != nil {
		var canonical *pc.Error
		if errors.As(err, &canonical) && canonical.Code == pc.ErrCodeInvalidRequest {
			out.Result = pc.MappingUnmapped
			return out, nil
		}
		return nil, err
	}
	out.Result, out.MismatchedFields = pc.CompareExpectedCodes(res, req.ExpectedProviderPlan, req.ExpectedProviderBillingCode)
	return out, nil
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
	return u.writeStatus(ctx, sentWrite{op: pc.OpSIMActivate, noun: "activation", key: req.IdempotencyKey, iccid: req.Subscriber.ICCID,
		shows:    func(line *pc.SubscriberGetResponse) bool { return line.State == pc.ServiceActive },
		notified: func(op *invocation.Operation) bool { return u.callbackNamesICCID(op, req.Subscriber.ICCID) }})
}

// sentWrite is a provisioning write asked about by its key.
type sentWrite struct {
	op         pc.Operation
	noun       string
	key, iccid string
	// shows reports whether a read of the line on iccid proves the write.
	shows func(*pc.SubscriberGetResponse) bool
	// notified reports whether the provider's own notification proves it. Nil
	// where only a read can.
	notified func(*invocation.Operation) bool
}

func (u *usecase) writeStatus(ctx context.Context, w sentWrite) (*pc.ActivationStatus, error) {
	if u.operations == nil {
		return nil, pc.NewError(pc.ErrCodeUnsupported, w.noun+" tracking is not configured on this deployment", "", "")
	}
	// The same resolution the write used: same tenant, brand and rules.
	conn, err := u.resolveConnector(ctx, pc.CapabilityProvisioning, w.op)
	if err != nil {
		return nil, err
	}
	op, err := u.operations.OperationByKey(ctx, conn.ConnectorID, w.key)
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
		u.logger.WarnContext(ctx, w.noun+" was sent through another connection of the tenant",
			slog.String("sent_connector_id", op.ConnectorID), slog.String("current_connector_id", conn.ConnectorID))
		return u.withLookupEvidence(ctx, w, out, pc.ActivationOutcomeUnknown,
			"the "+w.noun+" was sent through a connection that has since changed; its outcome is unknown")
	}
	out.ProviderResultCode = op.ProviderResultCode
	if op.CompletedResultCode != "" {
		out.ProviderResultCode = op.CompletedResultCode
	}

	if op.ClaimState != invocation.KeyCompleted {
		if u.now().Sub(op.ClaimedAt) <= invocationUC.StaleClaimAfter {
			out.Status = pc.ActivationInProgress
			out.Detail = "the " + w.noun + " request is still running"
			return out, nil
		}
		// Interrupted after claiming: it may have reached the provider. Only the
		// provider's state can say.
		return u.withLookupEvidence(ctx, w, out, pc.ActivationOutcomeUnknown,
			"the "+w.noun+" request was interrupted; its outcome is unknown")
	}

	// A refusal is definite: the provider answered that it did not apply it.
	if refused(op) {
		out.Status = pc.ActivationRejected
		out.Detail = "the provider refused the " + w.noun
		return out, nil
	}

	if op.CompletionFinal && op.CompletedOutcome == invocation.OutcomeSuccess && w.notified != nil {
		if w.notified(op) {
			out.Status, out.ConfirmedBy = pc.ActivationConfirmed, pc.ConfirmedByCallback
			// The notification carries no number in clear; the read supplies it.
			u.readSubscriber(ctx, w, out)
			return out, nil
		}
		u.logger.WarnContext(ctx, "activation notification does not name the activated ICCID; not taken as confirmation",
			slog.String("invocation_id", op.InvocationID))
	}

	base, detail := pc.ActivationPending, "the provider accepted the "+w.noun+" and has not yet confirmed it"
	switch op.Outcome {
	case invocation.OutcomeSuccess, invocation.OutcomePending:
	default:
		// TIMEOUT, OUTCOME_UNKNOWN, PROVIDER_ERROR, TRANSPORT_ERROR after
		// dispatch: it may have been applied.
		base, detail = pc.ActivationOutcomeUnknown, "the "+w.noun+" reached the provider and its outcome is unknown"
	}
	return u.withLookupEvidence(ctx, w, out, base, detail)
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

// withLookupEvidence reads the subscriber by ICCID. The result asked for, on the
// same ICCID, confirms; anything else leaves base standing. A failed read is not evidence
// either way.
func (u *usecase) withLookupEvidence(ctx context.Context, w sentWrite, out *pc.ActivationStatus,
	base pc.ActivationStatusCode, detail string) (*pc.ActivationStatus, error) {
	out.Status, out.Detail = base, detail
	if u.readSubscriber(ctx, w, out) {
		out.Status, out.ConfirmedBy, out.Detail = pc.ActivationConfirmed, pc.ConfirmedBySubscriberLookup, ""
	}
	return out, nil
}

// readSubscriber reads the subscriber by the write's ICCID and records its state
// and number on out. It reports whether the read proves the write.
func (u *usecase) readSubscriber(ctx context.Context, w sentWrite, out *pc.ActivationStatus) bool {
	iccid := guardrail.Normalize(guardrail.IdentifierICCID, w.iccid)
	res, err := u.GetSubscriber(ctx, &pc.SubscriberGetRequest{Subscriber: pc.SubscriberRef{ICCID: w.iccid}})
	if err != nil {
		u.logger.InfoContext(ctx, "subscriber read for "+w.noun+" evidence failed",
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
	if !w.shows(resp) {
		return false
	}
	out.MSISDN = resp.Subscriber.MSISDN
	return true
}
