package incident

import (
	"strings"
	"testing"
)

func TestCheckTransition(t *testing.T) {
	cases := []struct {
		from, to, note string
		want           error
	}{
		{StatusOpen, StatusInvestigating, "", nil},
		{StatusOpen, StatusResolved, "credential rotated, logins succeed", nil},
		{StatusInvestigating, StatusResolved, "rate policy corrected", nil},
		{StatusResolved, StatusClosed, "", nil},
		{StatusOpen, StatusResolved, " ", ErrResolutionNote},
		{StatusOpen, StatusResolved, strings.Repeat("x", MaxResolutionNote+1), ErrResolutionNote},
		{StatusOpen, StatusClosed, "", ErrTransition}, // must be resolved first, with a note
		{StatusResolved, StatusOpen, "", ErrTransition},
		{StatusClosed, StatusOpen, "", ErrTransition},
		{StatusInvestigating, StatusOpen, "", ErrTransition},
		{StatusResolved, StatusResolved, "again", ErrTransition},
	}
	for _, c := range cases {
		if got := CheckTransition(c.from, c.to, c.note); got != c.want {
			t.Errorf("%s -> %s: got %v, want %v", c.from, c.to, got, c.want)
		}
	}
}
