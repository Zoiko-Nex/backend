package providergateway

import (
	"context"

	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// ChangeLine sends one change to a line in service. The invocation layer asks
// for the line's SIM-change lock and account lock and alerts the customer, as
// for every other call; a refusal there reaches the caller as DECLINED.
func (u *usecase) ChangeLine(ctx context.Context, req *pc.LineChangeRequest) (*Result, error) {
	if req == nil {
		return nil, pc.NewError(pc.ErrCodeInvalidRequest, "a line change requires a request body", "", "")
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	var canonical any = req
	switch req.Change {
	case pc.LineSuspend, pc.LineRestore, pc.LineTerminate:
		canonical = &pc.ServiceChangeRequest{Subscriber: req.Subscriber, Reason: req.Reason, IdempotencyKey: req.IdempotencyKey}
	}
	return u.sendProvisioningWrite(ctx, req.Change.Operation(), canonical)
}

// LineChangeStatus reports what became of a change. Only a read of the line
// that shows the result confirms it.
func (u *usecase) LineChangeStatus(ctx context.Context, req *pc.LineChangeStatusRequest) (*pc.ActivationStatus, error) {
	if req == nil {
		return nil, pc.NewError(pc.ErrCodeInvalidRequest, "a line change status request requires a body", "", "")
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	out, err := u.writeStatus(ctx, sentWrite{op: req.Change.Operation(), noun: "line change", key: req.IdempotencyKey,
		iccid: req.SIM(), shows: req.Shows})
	if out != nil && req.Change != pc.LineChangeNumber {
		out.MSISDN = "" // the caller named the number itself
	}
	return out, err
}
