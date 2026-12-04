// Package incident is the workflow of an integration incident: opened by a
// connector alert or a reconciliation escalation, worked by a person.
package incident

import (
	"errors"
	"strings"
)

const (
	StatusOpen          = "OPEN"
	StatusInvestigating = "INVESTIGATING"
	StatusResolved      = "RESOLVED"
	StatusClosed        = "CLOSED"
)

// MaxResolutionNote is the column's length.
const MaxResolutionNote = 1000

var (
	ErrTransition     = errors.New("incident cannot move to that status")
	ErrResolutionNote = errors.New("a resolution needs a note saying what was found and done")
)

// CheckTransition validates a requested status change.
//
// OPEN → INVESTIGATING takes it; OPEN|INVESTIGATING → RESOLVED needs a note;
// RESOLVED → CLOSED confirms it. Once an incident leaves OPEN/INVESTIGATING the
// same condition may raise a new one, so resolving is what re-arms an alert.
// Nothing reopens: a recurrence is a new incident, with its own time.
func CheckTransition(from, to, note string) error {
	switch {
	case from == StatusOpen && to == StatusInvestigating:
		return nil
	case (from == StatusOpen || from == StatusInvestigating) && to == StatusResolved:
		note = strings.TrimSpace(note)
		if note == "" || len(note) > MaxResolutionNote {
			return ErrResolutionNote
		}
		return nil
	case from == StatusResolved && to == StatusClosed:
		return nil
	default:
		return ErrTransition
	}
}
