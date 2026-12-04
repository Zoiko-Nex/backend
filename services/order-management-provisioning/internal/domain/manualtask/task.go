// Package manualtask is the manual fulfilment work queue (issue #68).
//
// A Task is created when a provisioning record whose fulfilment route is
// MANUAL starts provisioning. An internal operator claims it, carries out the
// work at the supplier (e.g. EE Mobile activation through BT Ops), and then
// completes or fails it. Completion and failure drive the provisioning record
// and the order through their own domain transitions; a Task never writes an
// order or provisioning status itself.
//
// Data class B: state-machine controlled, soft delete only, every change
// produces an outbox event and an append-only Action.
package manualtask

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// Task lifecycle.
const (
	StatusOpen      = "OPEN"
	StatusClaimed   = "CLAIMED"
	StatusCompleted = "COMPLETED"
	StatusFailed    = "FAILED"
	StatusCancelled = "CANCELLED"
)

// Task types. Only mobile activation exists today.
const (
	TypeMobileActivation = "MOBILE_ACTIVATION"
)

// Action names recorded in the audit trail.
const (
	ActionCreated   = "CREATED"
	ActionClaimed   = "CLAIMED"
	ActionReleased  = "RELEASED"
	ActionCompleted = "COMPLETED"
	ActionFailed    = "FAILED"
	ActionCancelled = "CANCELLED"
)

// Event types (ordering outbox, domain.entity.action.v1).
const (
	EventCreated   = "ordering.manual_task.created.v1"
	EventClaimed   = "ordering.manual_task.claimed.v1"
	EventReleased  = "ordering.manual_task.released.v1"
	EventCompleted = "ordering.manual_task.completed.v1"
	EventFailed    = "ordering.manual_task.failed.v1"
	EventCancelled = "ordering.manual_task.cancelled.v1"
)

// Limits on operator-supplied text.
const (
	MaxNotesLength             = 2000
	MaxReasonLength            = 1000
	MaxProviderReferenceLength = 128
)

var (
	ErrInvalidTransition   = errors.New("invalid manual task state transition")
	ErrNotAssignee         = errors.New("the task is claimed by another operator")
	ErrMissingOperator     = errors.New("an operator identity is required")
	ErrMissingTenantID     = errors.New("tenant ID is required")
	ErrMissingReference    = errors.New("order_id and provisioning_id are required")
	ErrInvalidSupplierCode = errors.New("supplier_code must be 2-64 characters of A-Z, 0-9 and _, starting with a letter")
	ErrInvalidTaskType     = errors.New("unsupported manual task type")
	ErrInvalidProviderRef  = errors.New("provider_reference is required: 1-128 printable characters")
	ErrInvalidNetworkID    = errors.New("network_identity must be 6-32 digits, optionally prefixed with +")
	ErrMissingNetworkID    = errors.New("network_identity is required: the provisioning record has none to keep")
	ErrInvalidNotes        = errors.New("operator_notes must be at most 2000 printable characters")
	ErrMissingReason       = errors.New("a reason is required")
	ErrInvalidReason       = errors.New("reason must be at most 1000 printable characters")
	ErrVersionConflict     = errors.New("optimistic lock conflict: the task changed concurrently")
	ErrMissingEvidence     = errors.New("completion requires an evidence reference")
	ErrMissingResidency    = errors.New("data_residency_region is required (ZN-ADR-007)")
	// ErrOpenTaskExists: the provisioning record already has an OPEN or CLAIMED
	// task (uq_manual_task_open_per_provisioning).
	ErrOpenTaskExists = errors.New("an open manual task already exists for this provisioning record")
	// ErrManualFulfilmentRequired: a generic activation was attempted on work
	// that belongs to the manual queue. It must be completed (or failed) as a
	// manual task, which records the operator and evidence.
	ErrManualFulfilmentRequired = errors.New("this work is routed to the manual fulfilment queue: complete or fail its manual task instead")
	// ErrManualQueueUnavailable: MANUAL routing was requested but this
	// deployment has no manual task store wired, so the task cannot be created.
	ErrManualQueueUnavailable = errors.New("manual fulfilment queue is not configured")
)

var (
	supplierCodePattern   = regexp.MustCompile(`^[A-Z][A-Z0-9_]{1,63}$`)
	networkIdentityFormat = regexp.MustCompile(`^\+?[0-9]{6,32}$`)
)

var validTaskTypes = map[string]bool{TypeMobileActivation: true}

// legalTransitions is the task state machine. Every mutating method goes
// through transition(); nothing assigns Status directly.
var legalTransitions = map[string][]string{
	StatusOpen:      {StatusClaimed, StatusCancelled},
	StatusClaimed:   {StatusOpen, StatusCompleted, StatusFailed, StatusCancelled},
	StatusCompleted: {},
	StatusFailed:    {},
	StatusCancelled: {},
}

// IsOpenStatus reports whether status is non-terminal (the task still needs an
// operator). The database allows one open task per provisioning record.
func IsOpenStatus(status string) bool { return status == StatusOpen || status == StatusClaimed }

// ValidStatus reports whether status is a task status.
func ValidStatus(status string) bool {
	_, ok := legalTransitions[status]
	return ok
}

// Task is the aggregate root of the manual fulfilment queue.
type Task struct {
	TaskID         string
	TenantID       string
	BrandID        string
	OrderID        string
	ProvisioningID string
	SupplierCode   string
	TaskType       string
	Status         string

	AssignedTo string
	ClaimedAt  *time.Time

	ResolvedBy        string
	ResolvedAt        *time.Time
	ResolutionReason  string
	ProviderReference string
	NetworkIdentity   string
	OperatorNotes     string

	EvidenceID      string
	EvidenceEventID string

	// Mandatory baseline
	CountryCode         string
	JurisdictionCode    string
	DataResidencyRegion string
	Version             int
	CreatedAt           time.Time
	CreatedBy           string
	UpdatedAt           time.Time
	UpdatedBy           string
	CorrelationID       string
	CausationID         string
	TraceID             string
	SourceSystem        string
}

// Action is one row of the append-only audit trail.
type Action struct {
	ActionID            string
	TaskID              string
	TenantID            string
	BrandID             string
	Action              string
	FromStatus          string
	ToStatus            string
	Actor               string
	Reason              string
	DataResidencyRegion string
	CorrelationID       string
	CausationID         string
	TraceID             string
	SourceSystem        string
	CreatedAt           time.Time
}

// Event is the outbox payload for every task event. It deliberately carries no
// operator notes and no network identity: notes are free text that could hold
// personal data, and the network identity (MSISDN/ICCID) already travels on
// the provisioning event that owns it.
type Event struct {
	TaskID              string    `json:"task_id"`
	TenantID            string    `json:"tenant_id"`
	BrandID             string    `json:"brand_id"`
	OrderID             string    `json:"order_id"`
	ProvisioningID      string    `json:"provisioning_id"`
	SupplierCode        string    `json:"supplier_code"`
	TaskType            string    `json:"task_type"`
	Status              string    `json:"status"`
	PreviousStatus      string    `json:"previous_status,omitempty"`
	EventType           string    `json:"event_type"`
	Actor               string    `json:"actor"`
	AssignedTo          string    `json:"assigned_to,omitempty"`
	ProviderReference   string    `json:"provider_reference,omitempty"`
	EvidenceID          string    `json:"evidence_id,omitempty"`
	Reason              string    `json:"reason,omitempty"`
	DataResidencyRegion string    `json:"data_residency_region"`
	JurisdictionCode    string    `json:"jurisdiction_code,omitempty"`
	CorrelationID       string    `json:"correlation_id"`
	CausationID         string    `json:"causation_id,omitempty"`
	Timestamp           time.Time `json:"timestamp"`
}

// Change is what every successful mutation returns: the event to write to the
// outbox and the audit row to append, both in the same transaction as the task.
type Change struct {
	Event  *Event
	Action *Action
}

// Open creates a task in OPEN for a MANUAL provisioning record.
func Open(
	taskID, tenantID, brandID, orderID, provisioningID, supplierCode, taskType,
	countryCode, jurisdictionCode, dataResidencyRegion,
	correlationID, causationID, traceID, sourceSystem, actor string,
	now time.Time,
) (*Task, *Change, error) {
	switch {
	case tenantID == "":
		return nil, nil, ErrMissingTenantID
	case orderID == "" || provisioningID == "":
		return nil, nil, ErrMissingReference
	case !supplierCodePattern.MatchString(supplierCode):
		return nil, nil, ErrInvalidSupplierCode
	case !validTaskTypes[taskType]:
		return nil, nil, ErrInvalidTaskType
	case dataResidencyRegion == "":
		return nil, nil, ErrMissingResidency
	case strings.TrimSpace(actor) == "":
		return nil, nil, ErrMissingOperator
	}
	t := &Task{
		TaskID: taskID, TenantID: tenantID, BrandID: brandID,
		OrderID: orderID, ProvisioningID: provisioningID,
		SupplierCode: supplierCode, TaskType: taskType, Status: StatusOpen,
		CountryCode: countryCode, JurisdictionCode: jurisdictionCode,
		DataResidencyRegion: dataResidencyRegion, Version: 1,
		CreatedAt: now, CreatedBy: actor, UpdatedAt: now, UpdatedBy: actor,
		CorrelationID: correlationID, CausationID: causationID, TraceID: traceID,
		SourceSystem: sourceSystem,
	}
	return t, t.change(EventCreated, ActionCreated, "", actor, ""), nil
}

// Claim assigns an OPEN task to operator.
func (t *Task) Claim(operator string, now time.Time) (*Change, error) {
	if strings.TrimSpace(operator) == "" {
		return nil, ErrMissingOperator
	}
	from := t.Status
	if err := t.transition(StatusClaimed, now, operator); err != nil {
		return nil, err
	}
	t.AssignedTo = operator
	at := now
	t.ClaimedAt = &at
	return t.change(EventClaimed, ActionClaimed, from, operator, ""), nil
}

// Release returns a CLAIMED task to OPEN. Only the claimant may release it.
func (t *Task) Release(operator, reason string, now time.Time) (*Change, error) {
	if err := t.requireAssignee(operator); err != nil {
		return nil, err
	}
	if err := validateOptionalText(reason, MaxReasonLength, ErrInvalidReason); err != nil {
		return nil, err
	}
	from := t.Status
	if err := t.transition(StatusOpen, now, operator); err != nil {
		return nil, err
	}
	t.AssignedTo = ""
	t.ClaimedAt = nil
	return t.change(EventReleased, ActionReleased, from, operator, reason), nil
}

// CompletionInput is what the operator reports when the supplier has done the
// work. networkIdentity may be empty when the provisioning record already holds
// one (existingNetworkIdentity), which is then kept.
type CompletionInput struct {
	ProviderReference       string
	NetworkIdentity         string
	ExistingNetworkIdentity string
	OperatorNotes           string
}

// ValidateCompletion checks the operator's report without changing the task,
// so the usecase can refuse bad input before anything external (evidence) is
// called.
func ValidateCompletion(in CompletionInput) error {
	ref := strings.TrimSpace(in.ProviderReference)
	if ref == "" || len(ref) > MaxProviderReferenceLength || !printable(ref) {
		return ErrInvalidProviderRef
	}
	if in.NetworkIdentity != "" {
		if !networkIdentityFormat.MatchString(in.NetworkIdentity) {
			return ErrInvalidNetworkID
		}
	} else if strings.TrimSpace(in.ExistingNetworkIdentity) == "" {
		return ErrMissingNetworkID
	}
	return validateOptionalText(in.OperatorNotes, MaxNotesLength, ErrInvalidNotes)
}

// CheckCanResolve reports whether operator may complete or fail the task now:
// it must be CLAIMED, and by this operator.
func (t *Task) CheckCanResolve(operator string) error {
	if t.Status != StatusClaimed {
		return fmt.Errorf("%w: task is %s, it must be CLAIMED", ErrInvalidTransition, t.Status)
	}
	return t.requireAssignee(operator)
}

// Complete records the operator's completion. evidenceID is the Evidence Ledger
// reference for this completion and is mandatory.
func (t *Task) Complete(operator string, in CompletionInput, evidenceID, evidenceEventID string, now time.Time) (*Change, error) {
	if err := t.CheckCanResolve(operator); err != nil {
		return nil, err
	}
	if err := ValidateCompletion(in); err != nil {
		return nil, err
	}
	if strings.TrimSpace(evidenceID) == "" {
		return nil, ErrMissingEvidence
	}
	from := t.Status
	if err := t.transition(StatusCompleted, now, operator); err != nil {
		return nil, err
	}
	t.ProviderReference = strings.TrimSpace(in.ProviderReference)
	if in.NetworkIdentity != "" {
		t.NetworkIdentity = in.NetworkIdentity
	} else {
		t.NetworkIdentity = in.ExistingNetworkIdentity
	}
	t.OperatorNotes = in.OperatorNotes
	t.EvidenceID = evidenceID
	t.EvidenceEventID = evidenceEventID
	t.resolve(operator, "", now)
	return t.change(EventCompleted, ActionCompleted, from, operator, ""), nil
}

// ValidateFailure checks a failure report without changing the task.
func ValidateFailure(reason, notes string) error {
	if strings.TrimSpace(reason) == "" {
		return ErrMissingReason
	}
	if err := validateOptionalText(reason, MaxReasonLength, ErrInvalidReason); err != nil {
		return err
	}
	return validateOptionalText(notes, MaxNotesLength, ErrInvalidNotes)
}

// Fail records that the supplier could not do the work.
func (t *Task) Fail(operator, reason, notes string, now time.Time) (*Change, error) {
	if err := t.CheckCanResolve(operator); err != nil {
		return nil, err
	}
	if err := ValidateFailure(reason, notes); err != nil {
		return nil, err
	}
	from := t.Status
	if err := t.transition(StatusFailed, now, operator); err != nil {
		return nil, err
	}
	t.OperatorNotes = notes
	t.resolve(operator, strings.TrimSpace(reason), now)
	return t.change(EventFailed, ActionFailed, from, operator, strings.TrimSpace(reason)), nil
}

// Cancel closes an open task because the work is no longer wanted (the order or
// provisioning record was failed or cancelled through another route). actor may
// be a system identity.
func (t *Task) Cancel(actor, reason string, now time.Time) (*Change, error) {
	if strings.TrimSpace(actor) == "" {
		return nil, ErrMissingOperator
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil, ErrMissingReason
	}
	if len(reason) > MaxReasonLength {
		reason = reason[:MaxReasonLength]
	}
	from := t.Status
	if err := t.transition(StatusCancelled, now, actor); err != nil {
		return nil, err
	}
	t.resolve(actor, reason, now)
	return t.change(EventCancelled, ActionCancelled, from, actor, reason), nil
}

func (t *Task) requireAssignee(operator string) error {
	if strings.TrimSpace(operator) == "" {
		return ErrMissingOperator
	}
	if t.Status == StatusClaimed && t.AssignedTo != operator {
		return ErrNotAssignee
	}
	return nil
}

func (t *Task) resolve(actor, reason string, now time.Time) {
	at := now
	t.ResolvedBy = actor
	t.ResolvedAt = &at
	t.ResolutionReason = reason
}

func (t *Task) transition(to string, now time.Time, actor string) error {
	targets, ok := legalTransitions[t.Status]
	if !ok {
		return fmt.Errorf("%w: unknown state %q", ErrInvalidTransition, t.Status)
	}
	for _, target := range targets {
		if target == to {
			t.Status = to
			t.Version++
			t.UpdatedAt = now
			t.UpdatedBy = actor
			return nil
		}
	}
	return fmt.Errorf("%w: %s → %s not permitted", ErrInvalidTransition, t.Status, to)
}

func (t *Task) change(eventType, action, from, actor, reason string) *Change {
	return &Change{
		Event: &Event{
			TaskID: t.TaskID, TenantID: t.TenantID, BrandID: t.BrandID,
			OrderID: t.OrderID, ProvisioningID: t.ProvisioningID,
			SupplierCode: t.SupplierCode, TaskType: t.TaskType,
			Status: t.Status, PreviousStatus: from, EventType: eventType,
			Actor: actor, AssignedTo: t.AssignedTo,
			ProviderReference: t.ProviderReference, EvidenceID: t.EvidenceID,
			Reason:              reason,
			DataResidencyRegion: t.DataResidencyRegion, JurisdictionCode: t.JurisdictionCode,
			CorrelationID: t.CorrelationID, CausationID: t.CausationID,
			Timestamp: t.UpdatedAt,
		},
		Action: &Action{
			TaskID: t.TaskID, TenantID: t.TenantID, BrandID: t.BrandID,
			Action: action, FromStatus: from, ToStatus: t.Status,
			Actor: actor, Reason: reason,
			DataResidencyRegion: t.DataResidencyRegion,
			CorrelationID:       t.CorrelationID, CausationID: t.CausationID,
			TraceID: t.TraceID, SourceSystem: t.SourceSystem,
			CreatedAt: t.UpdatedAt,
		},
	}
}

func validateOptionalText(s string, max int, errInvalid error) error {
	if len(s) > max {
		return errInvalid
	}
	for _, r := range s {
		if unicode.IsControl(r) && r != '\n' && r != '\t' && r != '\r' {
			return errInvalid
		}
	}
	return nil
}

func printable(s string) bool {
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}
