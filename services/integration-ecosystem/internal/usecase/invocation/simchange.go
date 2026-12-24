package invocation

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"zoikonex/integration-ecosystem/internal/domain/capability"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	"zoikonex/integration-ecosystem/internal/domain/invocation"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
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

// SIMChangeAnswer is the lock owner's answer for one line. RequestID names
// the recorded check, which is confirmed right before the carrier call.
type SIMChangeAnswer struct {
	Allowed   bool
	Reason    string
	RequestID string
}

// SIMChangeChecker asks the lock owner (customer-account) about one line.
// ConfirmSIMChange rechecks an allowed check right before the carrier call:
// login and other work happen between the two, and a lock turned on in that
// time must stop the change (D08 A4).
type SIMChangeChecker interface {
	CheckSIMChange(ctx context.Context, tenantID, connectorID, msisdn string) (SIMChangeAnswer, error)
	ConfirmSIMChange(ctx context.Context, tenantID, requestID string) (SIMChangeAnswer, error)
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
// operation that does not change a SIM. It returns the recorded checks, which
// confirmSIMChanges rechecks right before each send.
func (u *usecase) checkSIMChange(ctx context.Context, conn *connector.Connector, interpreter ResponseInterpreter,
	inspector RequestInspector, op *capability.Operation, req Request) ([]string, error) {
	scope, ok := interpreter.(SIMChangeScope)
	if !ok || !scope.ChangesSIM(op) {
		return nil, nil
	}
	if inspector == nil {
		return nil, ErrSIMChangeUnverifiable
	}
	refs, complete := inspector.Subscribers(req.Body)
	if !complete {
		return nil, ErrSIMChangeUnverifiable
	}
	var numbers []string
	for _, ref := range refs {
		if ref.Type == guardrail.IdentifierMSISDN {
			numbers = append(numbers, ref.Value)
		}
	}
	if len(numbers) == 0 {
		return nil, ErrSIMChangeUnverifiable
	}
	if u.opts.SIMChanges == nil {
		return nil, fmt.Errorf("%w: no SIM-change checker is configured", ErrSIMChangeCheckUnavailable)
	}
	var checks []string
	for _, msisdn := range numbers {
		answer, err := u.opts.SIMChanges.CheckSIMChange(ctx, conn.TenantID, conn.ConnectorID, msisdn)
		decision := "ALLOWED"
		switch {
		case err != nil:
			decision = "UNCHECKED"
		case !answer.Allowed:
			decision = "REFUSED"
		}
		// The customer is alerted to every SIM-change request, refused ones
		// included, before anything is sent to the carrier.
		if alertErr := u.alertSIMChange(ctx, conn, interpreter, req, decision); alertErr != nil && err == nil && answer.Allowed {
			return nil, alertErr
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrSIMChangeCheckUnavailable, err)
		}
		if !answer.Allowed {
			return nil, fmt.Errorf("%w (%s)", ErrSIMChangeDenied, answer.Reason)
		}
		if answer.RequestID == "" {
			// Without it the check cannot be confirmed at the send.
			return nil, fmt.Errorf("%w: the check returned no request id", ErrSIMChangeCheckUnavailable)
		}
		checks = append(checks, answer.RequestID)
	}
	return checks, nil
}

// confirmSIMChanges rechecks every allowed check right before a send. Any
// refusal, or no answer, means nothing is sent.
func (u *usecase) confirmSIMChanges(ctx context.Context, conn *connector.Connector, checks []string) error {
	for _, id := range checks {
		answer, err := u.opts.SIMChanges.ConfirmSIMChange(ctx, conn.TenantID, id)
		if err != nil {
			return fmt.Errorf("%w: recheck before sending: %v", ErrSIMChangeCheckUnavailable, err)
		}
		if !answer.Allowed {
			return fmt.Errorf("%w (%s, rechecked before sending)", ErrSIMChangeDenied, answer.Reason)
		}
	}
	return nil
}

// SIMChangeAlerts queues the customer alert for a SIM-change request (D08,
// #196). The linealert usecase implements it.
type SIMChangeAlerts interface {
	AlertSIMChange(ctx context.Context, tenantID, brandID, connectorID, sourceRef, decision, msisdn, iccid string) error
}

// SIMChangeLineReader reads the number and current ICCID a SIM-change body is
// for, which the alert is sent to.
type SIMChangeLineReader interface {
	SIMChangeLine(body []byte) (msisdn, iccid string, ok bool)
}

// ErrSIMChangeAlertUnavailable: the customer alert could not be queued, so the
// SIM change is not sent (an alert must go out before the change).
var ErrSIMChangeAlertUnavailable = errors.New("SIM change refused: the customer alert could not be queued")

func (u *usecase) alertSIMChange(ctx context.Context, conn *connector.Connector, interpreter ResponseInterpreter,
	req Request, decision string) error {
	if u.opts.LineAlerts == nil {
		return fmt.Errorf("%w: no line alert queue is configured", ErrSIMChangeAlertUnavailable)
	}
	reader, ok := interpreter.(SIMChangeLineReader)
	if !ok {
		return fmt.Errorf("%w: this provider's SIM-change request cannot be read for an alert", ErrSIMChangeAlertUnavailable)
	}
	msisdn, iccid, ok := reader.SIMChangeLine(req.Body)
	if !ok {
		return fmt.Errorf("%w: the request does not name the line's msisdn and iccid", ErrSIMChangeAlertUnavailable)
	}
	// One alert per request: a retry with the same Idempotency-Key is the same
	// request. Without a key every call is its own request.
	sourceRef := strings.TrimSpace(req.IdempotencyKey)
	if sourceRef == "" {
		sourceRef = u.newID()
	}
	if err := u.opts.LineAlerts.AlertSIMChange(ctx, conn.TenantID, conn.BrandID, conn.ConnectorID, sourceRef, decision, msisdn, iccid); err != nil {
		u.logger.ErrorContext(ctx, "SIM-change customer alert could not be queued",
			"connector_id", conn.ConnectorID, "error", err.Error())
		return fmt.Errorf("%w: %v", ErrSIMChangeAlertUnavailable, err)
	}
	return nil
}

// SIM-change outcomes for the FCC SIM-change record (47 CFR 64.2010(h)(8)).

// OutcomeReader reads the ledger rows of the given operations in a period.
// The PostgreSQL ledger implements it.
type OutcomeReader interface {
	OutcomesForOperations(ctx context.Context, tenantID string, ops []invocation.OperationRef, from, to time.Time) ([]invocation.OutcomeRow, error)
}

// OutcomeReporter counts the carrier outcomes of SIM changes in a period. The
// gateway usecase implements it.
type OutcomeReporter interface {
	SIMChangeOutcomes(ctx context.Context, from, to time.Time) (*SIMChangeOutcomes, error)
}

var _ OutcomeReporter = (*usecase)(nil)

// SIMChangeOutcomes are the carrier outcomes of the SIM changes attempted in
// a period. InvocationIDs lists every call counted.
type SIMChangeOutcomes struct {
	Attempts            int            `json:"attempts"`
	Succeeded           int            `json:"succeeded"`
	RefusedByProtection int            `json:"refused_by_protection"`
	Failed              int            `json:"failed"`
	Pending             int            `json:"pending"`
	ByOutcome           map[string]int `json:"by_outcome"`
	InvocationIDs       []string       `json:"invocation_ids"`
}

var (
	ErrInvalidPeriod      = errors.New("the period's end must be after its start")
	ErrOutcomesUnreadable = errors.New("the invocation ledger cannot be read by period")
)

// simChangeRefusalPrefix starts every refusal checkSIMChange records.
const simChangeRefusalPrefix = "SIM change refused"

// SIMChangeOutcomes counts the calling tenant's SIM-change calls created in
// [from, to), across every connector whose provider marks an operation as
// changing a SIM.
func (u *usecase) SIMChangeOutcomes(ctx context.Context, from, to time.Time) (*SIMChangeOutcomes, error) {
	if !to.After(from) {
		return nil, ErrInvalidPeriod
	}
	reader, ok := u.ledger.(OutcomeReader)
	if !ok {
		return nil, ErrOutcomesUnreadable
	}
	tenantID := postgres.GetTenantID(ctx)
	conns, err := u.connectors.ListByTenant(ctx, tenantID, "", "")
	if err != nil {
		return nil, err
	}
	var refs []invocation.OperationRef
	for _, c := range conns {
		scope, ok := u.opts.Interpreters[strings.ToLower(strings.TrimSpace(c.ProviderName))].(SIMChangeScope)
		if !ok {
			continue
		}
		ops, err := u.operations.ListByConnector(ctx, c.ConnectorID)
		if err != nil {
			return nil, err
		}
		for i := range ops {
			if scope.ChangesSIM(&ops[i]) {
				refs = append(refs, invocation.OperationRef{ConnectorID: c.ConnectorID, OperationName: ops[i].OperationName})
			}
		}
	}
	out := &SIMChangeOutcomes{ByOutcome: map[string]int{}, InvocationIDs: []string{}}
	if len(refs) == 0 {
		return out, nil
	}
	rows, err := reader.OutcomesForOperations(ctx, tenantID, refs, from, to)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out.Attempts++
		out.ByOutcome[r.Outcome]++
		out.InvocationIDs = append(out.InvocationIDs, r.InvocationID)
		switch {
		case r.Outcome == invocation.OutcomeSuccess:
			out.Succeeded++
		case r.Outcome == invocation.OutcomeRejected && strings.HasPrefix(r.ErrorSummary, simChangeRefusalPrefix):
			out.RefusedByProtection++
		case r.Outcome == invocation.OutcomePending || r.Outcome == invocation.OutcomeOutcomeUnknown:
			out.Pending++
		default:
			out.Failed++
		}
	}
	return out, nil
}
