package dlq

import (
	"context"
	"errors"
	"strings"
	"time"
)

// ActionType is what an operator asked to do with a failed message.
type ActionType string

const (
	// ActionReplay re-runs a failed message. Single-actor, but authorized,
	// reasoned and evidenced (INT-REL-005).
	ActionReplay ActionType = "REPLAY"
	// ActionWriteOff abandons it permanently. INT-REL-006 maker-checker: the
	// requester cannot be the approver.
	ActionWriteOff ActionType = "WRITE_OFF"
)

// ActionStatus tracks a governed action through approval.
type ActionStatus string

const (
	ActionPendingApproval ActionStatus = "PENDING_APPROVAL"
	ActionExecuted        ActionStatus = "EXECUTED"
	ActionRejected        ActionStatus = "REJECTED"
)

// MinReasonLength matches the CHECK constraint on dlq_actions.reason. It is
// enforced in both places on purpose: the service gives a usable error message,
// and the constraint holds for any path that does not go through the service.
const MinReasonLength = 10

var (
	// ErrReasonRequired is returned for a missing or perfunctory reason.
	ErrReasonRequired = errors.New("a reason of at least 10 characters is required (INT-REL-005)")
	// ErrCaseReferenceRequired is returned when no case reference is supplied.
	ErrCaseReferenceRequired = errors.New("a case reference is required (INT-REL-005)")
	// ErrActorUnknown is returned when the request carries no attributable identity.
	ErrActorUnknown = errors.New("the action could not be attributed to an identity")
	// ErrSelfApproval is the INT-REL-006 maker-checker refusal.
	ErrSelfApproval = errors.New("the approver of a write-off cannot be its requester (INT-REL-006)")
	// ErrActionNotPending means there is nothing awaiting approval.
	ErrActionNotPending = errors.New("no write-off is pending approval for this action")
)

// Action is one governed operation on a DLQ record.
type Action struct {
	ActionID      string       `json:"action_id"`
	DLQID         string       `json:"dlq_id"`
	TenantID      string       `json:"-"`
	ActionType    ActionType   `json:"action_type"`
	Reason        string       `json:"reason"`
	CaseReference string       `json:"case_reference"`
	RequestedBy   string       `json:"requested_by"`
	ApprovedBy    string       `json:"approved_by,omitempty"`
	Status        ActionStatus `json:"status"`
	RequestedAt   time.Time    `json:"requested_at"`
	CorrelationID string       `json:"-"`
}

// ActionRepository persists governed DLQ actions.
type ActionRepository interface {
	Record(ctx context.Context, a Action) (string, error)
	Get(ctx context.Context, actionID string) (*Action, error)
	Approve(ctx context.Context, actionID, approver string) error
	ListForRecord(ctx context.Context, dlqID string) ([]Action, error)
}

// ValidateActionRequest checks what INT-REL-005 requires an operator to supply
// before the platform will act on their behalf.
func ValidateActionRequest(reason, caseReference, actor string) error {
	if len(strings.TrimSpace(reason)) < MinReasonLength {
		return ErrReasonRequired
	}
	if strings.TrimSpace(caseReference) == "" {
		return ErrCaseReferenceRequired
	}
	// "unknown" is what ActorFromContext returns for a request with no usable
	// claim. An action nobody can be identified with is not an authorized one.
	if actor == "" || actor == "unknown" {
		return ErrActorUnknown
	}
	return nil
}
