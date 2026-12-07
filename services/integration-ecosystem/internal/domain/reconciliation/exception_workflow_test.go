package reconciliation

import (
	"errors"
	"strings"
	"testing"
)

func TestCheckExceptionTransition(t *testing.T) {
	cases := []struct {
		from, to, note string
		want           error
	}{
		{ExceptionOpen, ExceptionInvestigating, "", nil},
		{ExceptionOpen, ExceptionResolved, "queried Nexus: line active, recorded", nil},
		{ExceptionInvestigating, ExceptionResolved, "not applied; re-issued with a new key", nil},
		{ExceptionOpen, ExceptionResolved, "   ", ErrResolutionNote},
		{ExceptionOpen, ExceptionResolved, strings.Repeat("x", MaxResolutionNote+1), ErrResolutionNote},
		{ExceptionOpen, ExceptionWrittenOff, "accept", ErrExceptionTransition}, // needs a second identity
		{ExceptionResolved, ExceptionOpen, "", ErrExceptionTransition},
		{ExceptionResolved, ExceptionResolved, "again", ErrExceptionTransition},
		{ExceptionInvestigating, ExceptionInvestigating, "", ErrExceptionTransition},
		{ExceptionInvestigating, ExceptionOpen, "", ErrExceptionTransition},
	}
	for _, c := range cases {
		if got := CheckExceptionTransition(c.from, c.to, c.note); !errors.Is(got, c.want) && got != c.want {
			t.Errorf("%s -> %s: got %v, want %v", c.from, c.to, got, c.want)
		}
	}
}
