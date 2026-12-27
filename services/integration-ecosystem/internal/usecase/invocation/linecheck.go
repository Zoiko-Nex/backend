package invocation

import (
	"context"
	"fmt"

	"zoikonex/integration-ecosystem/internal/domain/capability"
	"zoikonex/integration-ecosystem/internal/domain/connector"
)

// Some operations are sent only after customer-account, which holds the line's
// locks, allows them: a SIM change (simchange.go) and a line cancellation
// (cancellation.go). Both take the same two steps. Every line is checked before
// any credential is read, and checked again right before each send, because
// login takes time and a lock turned on meanwhile must stop the call (D08 A4).
// No answer is a refusal.

// LineCheckAnswer is the lock owner's answer for one line. RequestID names the
// recorded check, which is confirmed right before the carrier call.
type LineCheckAnswer struct {
	Allowed   bool
	Reason    string
	RequestID string
}

// lineGuard is how one kind of change is checked and refused.
type lineGuard struct {
	check       func(ctx context.Context, tenantID, connectorID, msisdn string) (LineCheckAnswer, error)
	confirm     func(ctx context.Context, tenantID, requestID string) (LineCheckAnswer, error)
	denied      error
	unavailable error
	// answered, when set, runs after each answer (ALLOWED, REFUSED or
	// UNCHECKED). Its error refuses a change that was allowed.
	answered func(decision string) error
}

// lineChecks are the allowed checks of one call. The zero value has none.
type lineChecks struct {
	guard lineGuard
	ids   []string
}

// checkLines checks the lines of an operation that needs it, and is a no-op for
// every other operation.
func (u *usecase) checkLines(ctx context.Context, conn *connector.Connector, interpreter ResponseInterpreter,
	inspector RequestInspector, op *capability.Operation, req Request) (lineChecks, error) {
	if checks, ok, err := u.checkSIMChange(ctx, conn, interpreter, inspector, op, req); ok {
		return checks, err
	}
	return u.checkCancellation(ctx, conn, interpreter, op, req)
}

// askLines asks about every line. One refusal, or no answer, refuses the call.
func askLines(ctx context.Context, conn *connector.Connector, numbers []string, g lineGuard) (lineChecks, error) {
	out := lineChecks{guard: g}
	for _, msisdn := range numbers {
		answer, err := g.check(ctx, conn.TenantID, conn.ConnectorID, msisdn)
		decision := "ALLOWED"
		switch {
		case err != nil:
			decision = "UNCHECKED"
		case !answer.Allowed:
			decision = "REFUSED"
		}
		if g.answered != nil {
			if aerr := g.answered(decision); aerr != nil && decision == "ALLOWED" {
				return lineChecks{}, aerr
			}
		}
		if err != nil {
			return lineChecks{}, fmt.Errorf("%w: %v", g.unavailable, err)
		}
		if !answer.Allowed {
			return lineChecks{}, fmt.Errorf("%w (%s)", g.denied, answer.Reason)
		}
		if answer.RequestID == "" {
			// Without it the check cannot be confirmed at the send.
			return lineChecks{}, fmt.Errorf("%w: the check returned no request id", g.unavailable)
		}
		out.ids = append(out.ids, answer.RequestID)
	}
	return out, nil
}

// confirm rechecks every allowed check right before a send. Any refusal, or no
// answer, means nothing is sent.
func (c lineChecks) confirm(ctx context.Context, conn *connector.Connector) error {
	for _, id := range c.ids {
		answer, err := c.guard.confirm(ctx, conn.TenantID, id)
		if err != nil {
			return fmt.Errorf("%w: recheck before sending: %v", c.guard.unavailable, err)
		}
		if !answer.Allowed {
			return fmt.Errorf("%w (%s, rechecked before sending)", c.guard.denied, answer.Reason)
		}
	}
	return nil
}
