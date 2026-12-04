package reconciliation

import (
	"errors"
	"strings"
)

// Reconciliation exception workflow (INT-REC-003).
//
// An exception is worked by a person: taken for investigation, then resolved with
// a note saying what was established. WRITTEN_OFF is deliberately not reachable
// here: a write-off accepts a break rather than explaining it, and needs a second
// identity the way a DLQ write-off does (INT-REL-006).
const (
	ExceptionOpen          = "OPEN"
	ExceptionInvestigating = "INVESTIGATING"
	ExceptionResolved      = "RESOLVED"
	ExceptionWrittenOff    = "WRITTEN_OFF"
)

var (
	ErrExceptionTransition = errors.New("exception cannot move to that status")
	ErrResolutionNote      = errors.New("a resolution needs a note saying what was established")
)

// MaxResolutionNote is the column's length.
const MaxResolutionNote = 1000

// CheckExceptionTransition validates a requested status change. The current
// status is checked again in the UPDATE, so a concurrent change cannot slip past.
func CheckExceptionTransition(from, to, note string) error {
	switch {
	case from == ExceptionOpen && to == ExceptionInvestigating:
		return nil
	case (from == ExceptionOpen || from == ExceptionInvestigating) && to == ExceptionResolved:
		note = strings.TrimSpace(note)
		if note == "" || len(note) > MaxResolutionNote {
			return ErrResolutionNote
		}
		return nil
	default:
		return ErrExceptionTransition
	}
}
