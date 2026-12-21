package workflow

import (
	"context"
	"errors"
	"fmt"

	"go.temporal.io/sdk/temporal"
)

// ErrNotImplemented is the cause of every saga activity and compensation
// failure: none of them performs its work yet (issue #113). They hold no
// order, provisioning, payment or activation dependency, so they cannot change
// anything; reporting success would let the workflow claim an order was
// validated, confirmed, provisioned or completed when nothing happened.
var ErrNotImplemented = errors.New("order saga activity is not implemented")

// NotImplementedErrorType is the Temporal application error type of an
// unimplemented activity. The error is non-retryable: retrying cannot help.
const NotImplementedErrorType = "ORDER_SAGA_ACTIVITY_NOT_IMPLEMENTED"

// Ready reports whether the saga may be hosted by a Temporal worker. It returns
// ErrNotImplemented until every activity and compensation below performs its
// real work with durable idempotency, and the saga has been reconciled with
// the order paths that already write order state (the order lifecycle API,
// the manual fulfilment queue and the retail activation saga). The server
// does not register the workflow while this returns an error.
func Ready() error {
	return ErrNotImplemented
}

func notImplemented(step string, input OrderFulfilmentInput) error {
	return temporal.NewNonRetryableApplicationError(
		fmt.Sprintf("order saga activity %s is not implemented; order %s was not changed", step, input.OrderID),
		NotImplementedErrorType, ErrNotImplemented)
}

// Activities defines the Temporal activities used by the Order Saga. It holds
// no dependencies: every method fails with ErrNotImplemented.
type Activities struct{}

// ─── Forward Actions ─────────────────────────────────────────────────────────

// ValidateOrder is meant to call order.BeginValidation() and save the order.
// Not implemented.
func (a *Activities) ValidateOrder(ctx context.Context, input OrderFulfilmentInput) error {
	return notImplemented("ValidateOrder", input)
}

// ConfirmOrder is meant to call order.Confirm() and save the order.
// Not implemented.
func (a *Activities) ConfirmOrder(ctx context.Context, input OrderFulfilmentInput) error {
	return notImplemented("ConfirmOrder", input)
}

// StartProvisioning is meant to call order.StartProvisioning(), create or
// start the provisioning record and call the network gateway. Not implemented.
func (a *Activities) StartProvisioning(ctx context.Context, input OrderFulfilmentInput) error {
	return notImplemented("StartProvisioning", input)
}

// CompleteOrder is meant to call order.Complete() and order.Activate().
// Not implemented.
func (a *Activities) CompleteOrder(ctx context.Context, input OrderFulfilmentInput) error {
	return notImplemented("CompleteOrder", input)
}

// ─── Compensating Actions (Saga Rollbacks) ───────────────────────────────────

// CompensateValidateOrder is meant to call order.Fail(). Not implemented.
func (a *Activities) CompensateValidateOrder(ctx context.Context, input OrderFulfilmentInput) error {
	return notImplemented("CompensateValidateOrder", input)
}

// CompensateConfirmOrder is meant to call order.Cancel() and release held
// funds. Not implemented.
func (a *Activities) CompensateConfirmOrder(ctx context.Context, input OrderFulfilmentInput) error {
	return notImplemented("CompensateConfirmOrder", input)
}

// CompensateProvisioning is meant to call provisioning.Fail() and tear down
// network resources. Not implemented.
func (a *Activities) CompensateProvisioning(ctx context.Context, input OrderFulfilmentInput) error {
	return notImplemented("CompensateProvisioning", input)
}
