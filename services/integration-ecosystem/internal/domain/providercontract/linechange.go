package providercontract

import (
	"regexp"
	"strings"
)

var usPostalCode = regexp.MustCompile(`^[0-9]{5}$`)

// Changes to a line that is already in service. Like an activation, a change is
// sent once per Idempotency-Key and is never confirmed by its own answer: only
// a later read of the subscriber says it happened (LineChangeStatusRequest).

// LineChange names what is changed.
type LineChange string

const (
	LineSuspend    LineChange = "SUSPEND"
	LineRestore    LineChange = "RESTORE"
	LineTerminate  LineChange = "TERMINATE"
	LineChangeSIM  LineChange = "CHANGE_SIM"
	LineChangePlan LineChange = "CHANGE_PLAN"
	// LineChangeNumber gives the line a new number, which the provider picks.
	LineChangeNumber LineChange = "CHANGE_NUMBER"
)

var lineChangeOperations = map[LineChange]Operation{
	LineSuspend:    OpSubscriberSuspend,
	LineRestore:    OpSubscriberRestore,
	LineTerminate:  OpSubscriberTerminate,
	LineChangeSIM:  OpSubscriberChangeSIM,
	LineChangePlan: OpSubscriberChangePlan,

	LineChangeNumber: OpSubscriberChangeNumber,
}

// Operation is the contract operation that makes the change, or "".
func (c LineChange) Operation() Operation { return lineChangeOperations[c] }

// IsLineChange reports whether op changes a line already in service.
func IsLineChange(op Operation) bool {
	for _, o := range lineChangeOperations {
		if o == op {
			return true
		}
	}
	return false
}

// LineChangeRequest changes one line. The number and the current SIM are both
// required: the line's locks are kept by number, and a pair cannot name a
// recycled number by mistake.
type LineChangeRequest struct {
	Change     LineChange    `json:"change"`
	Subscriber SubscriberRef `json:"subscriber"`
	// NewICCID is the SIM the line moves to (CHANGE_SIM only).
	NewICCID string `json:"new_iccid,omitempty"`
	// PlanReference is the canonical plan the line moves to (CHANGE_PLAN only).
	PlanReference string `json:"plan_reference,omitempty"`
	// PostalCode is the area the new number is picked from (CHANGE_NUMBER only).
	PostalCode string `json:"postal_code,omitempty"`
	// Reason is kept as evidence and never sent to the provider.
	Reason         string `json:"reason"`
	IdempotencyKey string `json:"idempotency_key"`
}

func (r *LineChangeRequest) Validate() error {
	if err := r.target(); err != nil {
		return err
	}
	return (&ServiceChangeRequest{Subscriber: r.Subscriber, Reason: r.Reason, IdempotencyKey: r.IdempotencyKey}).Validate(r.Change.Operation())
}

// target checks what is changed and to what.
func (r *LineChangeRequest) target() error {
	invalid := func(why string) error { return NewError(ErrCodeInvalidRequest, why, "", "") }
	iccid, next, plan := strings.TrimSpace(r.Subscriber.ICCID), strings.TrimSpace(r.NewICCID), strings.TrimSpace(r.PlanReference)
	area := strings.TrimSpace(r.PostalCode)
	switch {
	case r.Change.Operation() == "":
		return invalid("change must be SUSPEND, RESTORE, TERMINATE, CHANGE_SIM, CHANGE_PLAN or CHANGE_NUMBER")
	case strings.TrimSpace(r.Subscriber.MSISDN) == "" || iccid == "":
		return invalid("subscriber.msisdn and subscriber.iccid are both required")
	case (r.Change == LineChangeSIM) != (next != ""):
		return invalid("new_iccid is required for CHANGE_SIM and for nothing else")
	case next != "" && next == iccid:
		return invalid("new_iccid is the SIM the line already has")
	case (r.Change == LineChangePlan) != (plan != ""):
		return invalid("plan_reference is required for CHANGE_PLAN and for nothing else")
	case (r.Change == LineChangeNumber) != (area != ""):
		return invalid("postal_code is required for CHANGE_NUMBER and for nothing else")
	case area != "" && !usPostalCode.MatchString(area):
		return invalid("postal_code must be five digits")
	case IsBlockedManualReference(plan):
		return invalid("DXT0001 and DXT0002 are internal SKUs and are never accepted as a plan_reference")
	}
	return nil
}

// LineChangeStatusRequest asks what became of one change, by its key. It
// repeats the change, because evidence counts only when it shows that result.
type LineChangeStatusRequest struct {
	Change         LineChange    `json:"change"`
	Subscriber     SubscriberRef `json:"subscriber"`
	NewICCID       string        `json:"new_iccid,omitempty"`
	PlanReference  string        `json:"plan_reference,omitempty"`
	PostalCode     string        `json:"postal_code,omitempty"`
	IdempotencyKey string        `json:"idempotency_key"`
}

func (r *LineChangeStatusRequest) Validate() error {
	if strings.TrimSpace(r.IdempotencyKey) == "" {
		return NewError(ErrCodeInvalidRequest, "idempotency_key is required: it names the change being asked about", "", "")
	}
	return (&LineChangeRequest{Change: r.Change, Subscriber: r.Subscriber, NewICCID: r.NewICCID, PlanReference: r.PlanReference,
		PostalCode: r.PostalCode}).target()
}

// SIM is the ICCID the line has once the change is made.
func (r *LineChangeStatusRequest) SIM() string {
	if r.Change == LineChangeSIM {
		return r.NewICCID
	}
	return r.Subscriber.ICCID
}

// Shows reports whether a read of the line proves the change. The caller has
// already checked that the read names SIM().
func (r *LineChangeStatusRequest) Shows(line *SubscriberGetResponse) bool {
	switch r.Change {
	case LineSuspend:
		return line.State == ServiceSuspended
	case LineRestore:
		return line.State == ServiceActive
	case LineTerminate:
		return line.State == ServiceDeactivated
	case LineChangeSIM:
		// The new SIM must carry the line's own number, not one of its own. A
		// suspended line may change its SIM and stays suspended.
		return (line.State == ServiceActive || line.State == ServiceSuspended) &&
			strings.TrimSpace(line.Subscriber.ICCID) != "" && sameNumber(line.Subscriber.MSISDN, r.Subscriber.MSISDN)
	case LineChangePlan:
		return line.PlanReference != "" && line.PlanReference == strings.TrimSpace(r.PlanReference)
	case LineChangeNumber:
		// The line's own SIM must be named, and carry a number that is not the old one.
		return (line.State == ServiceActive || line.State == ServiceSuspended) && strings.TrimSpace(line.Subscriber.ICCID) != "" &&
			strings.TrimSpace(line.Subscriber.MSISDN) != "" && !sameNumber(line.Subscriber.MSISDN, r.Subscriber.MSISDN)
	}
	return false
}

// sameNumber compares two numbers by their digits. Only a leading 1 may differ:
// US numbers are written with and without it.
func sameNumber(a, b string) bool {
	digits := func(s string) string {
		s = strings.Map(func(c rune) rune {
			if c < '0' || c > '9' {
				return -1
			}
			return c
		}, s)
		if len(s) == 11 && s[0] == '1' {
			return s[1:]
		}
		return s
	}
	return digits(a) != "" && digits(a) == digits(b)
}
