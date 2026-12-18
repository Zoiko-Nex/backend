package invocation

import (
	"context"
	"errors"
	"fmt"

	"zoikonex/integration-ecosystem/internal/domain/capability"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/domain/guardrail"
)

// SIM-change protection (D08, backend #196; 47 CFR 64.2010(h)). Before a call
// that changes a line's SIM is sent to a carrier, the domain that holds the
// customer's SIM-change lock is asked. A lock refuses the call; so does any
// doubt — a line it does not hold, no answer, an unreadable request — because a
// UI flag or a check after the fact is not protection.

// SIMChangeScope is implemented by an interpreter whose provider has
// operations that change the SIM of an existing line.
type SIMChangeScope interface {
	ChangesSIM(op *capability.Operation) bool
}

// SIMChangeAnswer is the lock owner's answer for one line.
type SIMChangeAnswer struct {
	Allowed bool
	Reason  string
}

// SIMChangeChecker asks the lock owner (customer-account) about one line.
type SIMChangeChecker interface {
	CheckSIMChange(ctx context.Context, tenantID, connectorID, msisdn string) (SIMChangeAnswer, error)
}

var (
	// ErrSIMChangeDenied: the line's SIM-change lock is on, or the line cannot
	// be shown to be unlocked. The customer or an agent must act first.
	ErrSIMChangeDenied = errors.New("SIM change refused by the line's SIM-change protection")
	// ErrSIMChangeUnverifiable: the request does not name the line by number,
	// or could not be read, so its protection cannot be checked.
	ErrSIMChangeUnverifiable = errors.New("SIM change refused: the request does not name the line's msisdn, so its SIM-change lock cannot be checked")
	// ErrSIMChangeCheckUnavailable: the lock owner could not be asked, or is not
	// configured. Nothing is sent.
	ErrSIMChangeCheckUnavailable = errors.New("SIM change refused: the SIM-change lock could not be checked")
)

// checkSIMChange runs before any credential is resolved. It is a no-op for an
// operation that does not change a SIM.
func (u *usecase) checkSIMChange(ctx context.Context, conn *connector.Connector, interpreter ResponseInterpreter,
	inspector RequestInspector, op *capability.Operation, req Request) error {
	scope, ok := interpreter.(SIMChangeScope)
	if !ok || !scope.ChangesSIM(op) {
		return nil
	}
	if inspector == nil {
		return ErrSIMChangeUnverifiable
	}
	refs, complete := inspector.Subscribers(req.Body)
	if !complete {
		return ErrSIMChangeUnverifiable
	}
	var numbers []string
	for _, ref := range refs {
		if ref.Type == guardrail.IdentifierMSISDN {
			numbers = append(numbers, ref.Value)
		}
	}
	if len(numbers) == 0 {
		return ErrSIMChangeUnverifiable
	}
	if u.opts.SIMChanges == nil {
		return fmt.Errorf("%w: no SIM-change checker is configured", ErrSIMChangeCheckUnavailable)
	}
	for _, msisdn := range numbers {
		answer, err := u.opts.SIMChanges.CheckSIMChange(ctx, conn.TenantID, conn.ConnectorID, msisdn)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrSIMChangeCheckUnavailable, err)
		}
		if !answer.Allowed {
			return fmt.Errorf("%w (%s)", ErrSIMChangeDenied, answer.Reason)
		}
	}
	return nil
}
