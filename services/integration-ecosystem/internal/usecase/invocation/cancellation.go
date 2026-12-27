package invocation

import (
	"context"
	"errors"
	"fmt"

	"zoikonex/integration-ecosystem/internal/domain/capability"
	"zoikonex/integration-ecosystem/internal/domain/connector"
)

// Line cancellation protection (47 CFR 64.6402(k)). Before a call that cancels
// a line is sent to a carrier, customer-account is asked whether the line's
// account is locked. One locked line refuses the whole call, a batch included.

// CancellationScope is implemented by an interpreter whose provider has
// operations that cancel a line and are under the US account lock.
type CancellationScope interface {
	CancelsLine(op *capability.Operation) bool
	// CancelledLines reads the number of every line a cancellation body names.
	// ok is false when the body cannot be read or a line has no number.
	CancelledLines(body []byte) (msisdns []string, ok bool)
}

// CancellationChecker asks the lock owner (customer-account) about one line,
// and rechecks an allowed check right before the carrier call.
type CancellationChecker interface {
	CheckCancellation(ctx context.Context, tenantID, connectorID, msisdn string) (LineCheckAnswer, error)
	ConfirmCancellation(ctx context.Context, tenantID, requestID string) (LineCheckAnswer, error)
}

var (
	// ErrCancellationDenied: the line's account is locked, or the line cannot
	// be shown not to be on a locked account.
	ErrCancellationDenied = errors.New("line cancellation refused: the line is locked for now")
	// ErrCancellationUnverifiable: the request could not be read, or names a
	// line without its number.
	ErrCancellationUnverifiable = errors.New("line cancellation refused: every line must be named by its msisdn, so that its lock can be checked")
	// ErrCancellationCheckUnavailable: the lock owner could not be asked, or is
	// not configured. Nothing is sent.
	ErrCancellationCheckUnavailable = errors.New("line cancellation refused: the line's lock could not be checked")
)

// checkCancellation is a no-op for an operation that cancels no line.
func (u *usecase) checkCancellation(ctx context.Context, conn *connector.Connector, interpreter ResponseInterpreter,
	op *capability.Operation, req Request) (lineChecks, error) {
	scope, ok := interpreter.(CancellationScope)
	if !ok || !scope.CancelsLine(op) {
		return lineChecks{}, nil
	}
	numbers, ok := scope.CancelledLines(req.Body)
	if !ok || len(numbers) == 0 {
		return lineChecks{}, ErrCancellationUnverifiable
	}
	if u.opts.Cancellations == nil {
		return lineChecks{}, fmt.Errorf("%w: no cancellation checker is configured", ErrCancellationCheckUnavailable)
	}
	return askLines(ctx, conn, numbers, lineGuard{
		check: u.opts.Cancellations.CheckCancellation, confirm: u.opts.Cancellations.ConfirmCancellation,
		denied: ErrCancellationDenied, unavailable: ErrCancellationCheckUnavailable,
	})
}
